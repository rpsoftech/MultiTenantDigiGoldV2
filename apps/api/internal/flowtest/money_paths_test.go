package flowtest

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"math/rand"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

// This file guards every route and every code path that moves money or metal.
//
//   - moneyRoutes lists each state changing route. TestEveryWriteRouteIsClassified fails on a route that is in
//     neither moneyRoutes nor readOnlyWrites, so a new endpoint cannot ship without a decision.
//   - ledgerWriters lists each package that calls ledger.Post or ledger.Reverse. A new caller fails
//     TestEveryLedgerWriterIsClassified until it is listed with the test that replays it.
//   - TestMoneyWritesAreIdempotent replays every route of moneyRoutes with the same key, one after another and
//     all at once (after a first call, and from the start), and expects one result and at most one ledger entry.
//     It also replays as the other tenant.

// scenario is one write route made ready to call. call(true) sends the same request as the other tenant. call never
// touches t, so it is safe on any goroutine: a transport error comes back to the caller.
type scenario struct {
	call func(other bool) (Resp, error)
	// ids are the body fields that must be equal in every successful answer.
	ids []string
	// entries is how many ledger entries the write may add, however often it is sent.
	entries int
	// rows is a count query that must hold after the replays.
	rows     string
	wantRows int
}

type moneyRoute struct {
	route string // "METHOD /path" as the router registers it
	setup func(t *testing.T, e *Env) scenario
	// replayStatuses are the statuses a repeated call may answer. A first call must be 2xx.
	replayStatuses []int
}

func staffSessions(t *testing.T, e *Env) (a, b Session) {
	return e.Staff(t, e.A, "s@a.test", "owner"), e.Staff(t, e.B, "s@b.test", "owner")
}

// openCredit makes a pending counter credit of 1 g of gold in tenant A.
func openCredit(t *testing.T, e *Env, staff, cust Session) (uuid, otp string) {
	t.Helper()
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("open"), credit(cust, "gold", 600_000, 0))
	if cr.Status != 201 {
		t.Fatalf("create credit: %d %v", cr.Status, cr.Body)
	}
	code, ok := e.Notify.LastCode()
	if !ok {
		t.Fatal("no code")
	}
	return cr.Str("uuid"), code.OTP
}

// openWithdrawal makes a withdrawal request of 2 g in tenant A, funded first.
func openWithdrawal(t *testing.T, e *Env, staff, cust Session) (uuid, otp string) {
	t.Helper()
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("open"), wd("gold", 2000, "cash"))
	if cr.Status != 201 {
		t.Fatalf("create withdrawal: %d %v", cr.Status, cr.Body)
	}
	return cr.Str("uuid"), cr.Str("otp")
}

var moneyRoutes = []moneyRoute{
	purchaseCreateRoute, purchaseConfirmRoute, purchaseWebhookRoute, retryRefundRoute, retryVendorOrderRoute,
	{
		route: "POST /v1/admin/transactions/:uuid/reverse", replayStatuses: []int{200},
		setup: func(t *testing.T, e *Env) scenario {
			staffA, staffB := staffSessions(t, e)
			cust := e.Customer(t, e.A, "9876520009")
			e.Fund(t, staffA, cust, "gold", 600_000)
			w := invoiceWorld{e: e}
			path, key := "/v1/admin/transactions/"+w.lastTxn(t, cust)+"/reverse", Key("reverse")
			body := map[string]any{"reason": "typed the wrong amount"}
			return scenario{
				call: func(other bool) (Resp, error) {
					if other {
						return e.TryCall(staffB, "POST", path, key, body)
					}
					return e.TryCall(staffA, "POST", path, key, body)
				},
				ids: []string{"entry_uuid", "transaction_uuid"}, entries: 1,
				rows: `SELECT count(*) FROM audit_logs WHERE action = 'ledger.reversed'`, wantRows: 1,
			}
		},
	},
	{
		route: "POST /v1/counter/credits", replayStatuses: []int{200},
		setup: func(t *testing.T, e *Env) scenario {
			staffA, staffB := staffSessions(t, e)
			cust := e.Customer(t, e.A, "9876520001")
			key := Key("create")
			return scenario{
				call: func(other bool) (Resp, error) {
					if other {
						return e.TryCall(staffB, "POST", "/v1/counter/credits", key, credit(cust, "gold", 600_000, 0))
					}
					return e.TryCall(staffA, "POST", "/v1/counter/credits", key, credit(cust, "gold", 600_000, 0))
				},
				ids: []string{"uuid"}, rows: `SELECT count(*) FROM counter_credit_requests`, wantRows: 1,
			}
		},
	},
	{
		route: "POST /v1/counter/credits/:uuid/confirm", replayStatuses: []int{200},
		setup: func(t *testing.T, e *Env) scenario {
			staffA, staffB := staffSessions(t, e)
			cust := e.Customer(t, e.A, "9876520002")
			id, otp := openCredit(t, e, staffA, cust)
			path := "/v1/counter/credits/" + id + "/confirm"
			return scenario{
				call: func(other bool) (Resp, error) {
					if other {
						return e.TryCall(staffB, "POST", path, "", map[string]any{"otp": otp})
					}
					return e.TryCall(staffA, "POST", path, "", map[string]any{"otp": otp})
				},
				ids: []string{"uuid", "transaction_uuid"}, entries: 1,
				rows: `SELECT count(*) FROM transactions`, wantRows: 1,
			}
		},
	},
	{
		route: "POST /v1/counter/credits/:uuid/cancel", replayStatuses: []int{200},
		setup: func(t *testing.T, e *Env) scenario {
			staffA, staffB := staffSessions(t, e)
			cust := e.Customer(t, e.A, "9876520003")
			id, _ := openCredit(t, e, staffA, cust)
			path := "/v1/counter/credits/" + id + "/cancel"
			return scenario{
				call: func(other bool) (Resp, error) {
					if other {
						return e.TryCall(staffB, "POST", path, "", nil)
					}
					return e.TryCall(staffA, "POST", path, "", nil)
				},
				ids: []string{"uuid"}, rows: `SELECT count(*) FROM counter_credit_requests WHERE status = 'cancelled'`, wantRows: 1,
			}
		},
	},
	{
		route: "POST /v1/withdrawals", replayStatuses: []int{200},
		setup: func(t *testing.T, e *Env) scenario {
			staffA, _ := staffSessions(t, e)
			custA := e.Customer(t, e.A, "9876520004")
			custB := e.Customer(t, e.B, "9876520004")
			e.Fund(t, staffA, custA, "gold", 6_000_000)
			key := Key("wd-create")
			return scenario{
				call: func(other bool) (Resp, error) {
					if other {
						return e.TryCall(custB, "POST", "/v1/withdrawals", key, wd("gold", 2000, "cash"))
					}
					return e.TryCall(custA, "POST", "/v1/withdrawals", key, wd("gold", 2000, "cash"))
				},
				ids: []string{"uuid"}, rows: `SELECT count(*) FROM withdrawal_requests`, wantRows: 1,
				// the funding entry stays; the request itself adds none
			}
		},
	},
	{
		route: "POST /v1/withdrawals/:uuid/accept", replayStatuses: []int{200},
		setup: func(t *testing.T, e *Env) scenario {
			staffA, staffB := staffSessions(t, e)
			cust := e.Customer(t, e.A, "9876520005")
			e.Fund(t, staffA, cust, "gold", 6_000_000)
			id, _ := openWithdrawal(t, e, staffA, cust)
			path := "/v1/withdrawals/" + id + "/accept"
			return scenario{
				call: func(other bool) (Resp, error) {
					if other {
						return e.TryCall(staffB, "POST", path, "", nil)
					}
					return e.TryCall(staffA, "POST", path, "", nil)
				},
				ids: []string{"uuid"}, rows: `SELECT count(*) FROM withdrawal_requests WHERE status = 'accepted'`, wantRows: 1,
			}
		},
	},
	{
		route: "POST /v1/withdrawals/:uuid/complete", replayStatuses: []int{200},
		setup: func(t *testing.T, e *Env) scenario {
			staffA, staffB := staffSessions(t, e)
			cust := e.Customer(t, e.A, "9876520006")
			e.Fund(t, staffA, cust, "gold", 6_000_000)
			id, otp := openWithdrawal(t, e, staffA, cust)
			e.Call(t, staffA, "POST", "/v1/withdrawals/"+id+"/accept", "", nil)
			path := "/v1/withdrawals/" + id + "/complete"
			return scenario{
				call: func(other bool) (Resp, error) {
					if other {
						return e.TryCall(staffB, "POST", path, "", map[string]any{"otp": otp})
					}
					return e.TryCall(staffA, "POST", path, "", map[string]any{"otp": otp})
				},
				ids: []string{"uuid", "transaction_uuid"}, entries: 1,
				rows: `SELECT count(*) FROM transactions WHERE type = 'withdrawal'`, wantRows: 1,
			}
		},
	},
	{
		route: "POST /v1/withdrawals/:uuid/reject", replayStatuses: []int{200, 409},
		setup: func(t *testing.T, e *Env) scenario {
			staffA, staffB := staffSessions(t, e)
			cust := e.Customer(t, e.A, "9876520007")
			e.Fund(t, staffA, cust, "gold", 6_000_000)
			id, _ := openWithdrawal(t, e, staffA, cust)
			path := "/v1/withdrawals/" + id + "/reject"
			return scenario{
				call: func(other bool) (Resp, error) {
					if other {
						return e.TryCall(staffB, "POST", path, "", map[string]any{"reason": "no"})
					}
					return e.TryCall(staffA, "POST", path, "", map[string]any{"reason": "no"})
				},
				ids: []string{"uuid"}, rows: `SELECT count(*) FROM withdrawal_requests WHERE status = 'rejected'`, wantRows: 1,
			}
		},
	},
}

// readOnlyWrites are state changing routes that never write the ledger. Each says why that is safe.
var readOnlyWrites = map[string]string{
	"POST /v1/admin/customers/search":                                         "a lookup: writes only its audit row and rate limit event, no balances; owner and counter staff, covered by customersearch_test.go",
	"POST /v1/admin/customers/list":                                           "a read sent as a POST so that a name or number stays out of URLs; writes only the audit row and rate limit event of a phone filter; owner and accountant, covered by customerlist_test.go",
	"POST /v1/admin/customers/:uuid/phone":                                    "shows a full phone number and writes its audit row, no balances; owner only, refused while impersonating, covered by customerlist_test.go",
	"POST /v1/counter/customers":                                              "sends a code to add a walk-in customer: no account, balance or money is written; covered by walkin_test.go",
	"POST /v1/counter/customers/:uuid/confirm":                                "creates the customer account, once per phone number; no balance or money is written; covered by walkin_test.go",
	"POST /platform/v1/auth/login":                                            "second step only, covered by platform_test.go",
	"POST /platform/v1/auth/login/totp":                                       "platform session only, covered by platform_test.go",
	"POST /platform/v1/auth/login/totp/setup":                                 "second factor only, covered by platform_test.go",
	"POST /platform/v1/auth/login/totp/confirm":                               "platform session and second factor only, covered by platform_test.go",
	"POST /platform/v1/auth/logout":                                           "platform session only, covered by platform_test.go",
	"POST /platform/v1/auth/reverify":                                         "platform session only, covered by platform_test.go",
	"POST /platform/v1/auth/password":                                         "changes the caller's own platform password and ends their other sessions, no balances; covered by platform_account_test.go",
	"POST /platform/v1/admins/:uuid/password-reset":                           "gives another platform account a temporary password, no balances; god only, covered by platform_account_test.go",
	"POST /platform/v1/admins":                                                "platform account, no balances; god only, covered by platform_test.go",
	"PATCH /platform/v1/admins/:uuid":                                         "platform account, no balances; god only, covered by platform_test.go",
	"POST /platform/v1/terms":                                                 "publishes a KYC terms version, no balances; a repeat changes nothing; god only, covered by terms_test.go",
	"POST /platform/v1/tenants":                                               "creates a tenant and its owner, no balances; a repeat changes nothing; god only, covered by platform_test.go",
	"PUT /platform/v1/tenants/:tenant/status":                                 "tenant status, no balances; god only, covered by platform_test.go",
	"PUT /platform/v1/tenants/:tenant/plan":                                   "tenant plan, no balances; god only, covered by platform_test.go",
	"PUT /platform/v1/tenants/:tenant/platform-default":                       "which tenant's messaging settings are the fallback; god only, covered by platform_test.go",
	"POST /platform/v1/tenants/:tenant/impersonations":                        "audited session; what it then does goes through the tenant routes above; god only, covered by platform_test.go",
	"DELETE /platform/v1/impersonations/:uuid":                                "ends a session; god only, covered by platform_test.go",
	"PUT /platform/v1/tenants/:tenant/name":                                   "shop name, no balances; a repeat changes nothing; god only, covered by platform_domains_test.go",
	"POST /platform/v1/tenants/:tenant/domains":                               "adds an unverified domain, no balances; a repeat changes nothing; god only, covered by platform_domains_test.go",
	"POST /platform/v1/tenants/:tenant/domains/:domain/verify":                "marks a domain verified, no balances; a repeat changes nothing; god only, covered by platform_domains_test.go",
	"PUT /platform/v1/tenants/:tenant/domains/:domain/primary":                "which domain links use, no balances; a repeat changes nothing; god only, covered by platform_domains_test.go",
	"DELETE /platform/v1/tenants/:tenant/domains/:domain":                     "removes a domain, no balances; a repeat is not found; god only, covered by platform_domains_test.go",
	"PUT /platform/v1/tenants/:tenant/page-config":                            "page layout version, no balances; god and support, covered by platform_test.go",
	"POST /platform/v1/tenants/:tenant/page-config/versions/:version/restore": "page layout version, no balances; god and support, covered by platform_test.go",
	"PUT /platform/v1/tenants/:tenant/provider-configs/:kind":                 "sealed provider credentials, no balances; god only, covered by platform_test.go",
	"DELETE /platform/v1/tenants/:tenant/provider-configs/:kind":              "destroys provider credentials, no balances; god only, covered by platform_test.go",
	"POST /v1/admin/media":                                                    "stores a picture for the shop's pages (the same picture again is the stored one), no balances; owner only, covered by media_test.go",
	"PUT /v1/admin/page-config":                                               "saves the tenant's page layout as a new version (refused unless made from the live one), no balances; owner only, covered by pageconfig_test.go",
	"POST /v1/admin/page-config/versions/:version/restore":                    "saves a copy of an older page layout, same rule, no balances; owner only, covered by pageconfig_test.go",
	"PUT /v1/admin/pricing/:metal":                                            "saves the shop's pricing settings (audited, refused unless made from the stored ones, a repeat changes nothing), no balances; owner only, covered by pricingadmin_test.go",
	"POST /v1/sips":                                                           "starts a savings plan and writes no ledger entry (the worker debits, see ledgerWriters); idempotent on the key, covered by vault_test.go",
	"POST /v1/sips/:uuid/pause":                                               "changes a plan's state, no balances; a repeat is a no-op, covered by vault_test.go",
	"POST /v1/sips/:uuid/resume":                                              "changes a plan's state, no balances; a repeat is a no-op, covered by vault_test.go",
	"POST /v1/sips/:uuid/cancel":                                              "changes a plan's state, no balances; a repeat is a no-op, covered by vault_test.go",
	"POST /v1/quotes":                                                         "a rate lock: server priced, stored for a short time, moves no money or metal",
	"POST /v1/auth/staff/login":                                               "session only",
	"POST /v1/auth/staff/login/totp":                                          "session only",
	"POST /v1/auth/staff/login/totp/setup":                                    "second factor only",
	"POST /v1/auth/staff/login/totp/confirm":                                  "session and second factor only",
	"POST /v1/auth/staff/totp/setup":                                          "second factor only",
	"POST /v1/auth/staff/totp/confirm":                                        "second factor only",
	"POST /v1/auth/staff/totp/recovery-codes":                                 "second factor only",
	"POST /v1/auth/customer/otp/request":                                      "login code only",
	"POST /v1/auth/customer/otp/verify":                                       "session only",
	"POST /v1/auth/refresh":                                                   "session only",
	"POST /v1/auth/logout":                                                    "session only",
	"POST /v1/auth/logout-all":                                                "session only",
	"POST /v1/auth/sessions/:uuid/revoke":                                     "session only",
	"PUT /v1/profile":                                                         "the customer saves their own name, address and email, no balances; a repeat writes the same values, covered by profile_test.go",
	"POST /v1/kyc/verifications":                                              "identity checks, no balances",
	"POST /webhooks/notifications/:provider":                                  "delivery receipts for messages",
	"PUT /v1/admin/provider-configs/:kind":                                    "stores encrypted tenant provider credentials, no balances; owner only, covered by providerconfig_test.go",
	"DELETE /v1/admin/provider-configs/:kind":                                 "destroys encrypted tenant provider credentials, no balances; owner only, covered by providerconfig_test.go",
	"POST /v1/admin/api-keys":                                                 "makes an API key (hash stored, key shown once), no balances; owner only, covered by apikeys_test.go",
	"DELETE /v1/admin/api-keys/:uuid":                                         "revokes an API key, no balances; owner only, covered by apikeys_test.go",
	"POST /v1/admin/webhooks":                                                 "registers a webhook endpoint (secret sealed, shown once), no balances; owner only, covered by webhooks_test.go",
	"PATCH /v1/admin/webhooks/:uuid":                                          "changes a webhook endpoint, no balances; owner only, covered by webhooks_test.go",
	"POST /v1/admin/webhooks/:uuid/rotate-secret":                             "replaces the signing secret of an endpoint, no balances; owner only, covered by webhooks_test.go",
	"POST /v1/admin/webhooks/:uuid/test":                                      "queues a sample delivery to the tenant's own receiver, no balances; owner only, covered by webhooks_test.go",
	"DELETE /v1/admin/webhooks/:uuid":                                         "removes a webhook endpoint and wipes its secret, no balances; owner only, covered by webhooks_test.go",
	"POST /v1/admin/webhook-deliveries/:uuid/resend":                          "sends a logged webhook delivery again; the receiver dedupes on the event id, no balances; owner only, covered by webhooks_test.go",
	"POST /v1/admin/fraud/flags/:uuid/resolve":                                "closes a fraud flag with a note and lifts or blocks a hold on a withdrawal request; the ledger is never written; owner only, covered by fraud_test.go",
	"PUT /v1/admin/fraud/settings":                                            "saves the tenant's fraud limits as a new version, no balances; owner only, covered by fraud_test.go",
	"POST /v1/admin/exports":                                                  "registers a request for an export of the tenant's own data (idempotent on its key, audited), no balances; owner only, covered by export_test.go",
	"POST /v1/admin/exports/:uuid/link":                                       "signs an expiring download link for the tenant's own export (audited), no balances; owner only, covered by export_test.go",
	"POST /v1/invoices":                                                       "issues a GST invoice for a completed purchase; writes only invoice rows, never the ledger; one invoice per sale so a repeat returns the first, covered by invoice_test.go",
	"POST /v1/invoices/:uuid/download-link":                                   "signs an expiring link, writes nothing",
	"POST /v1/statements":                                                     "issues the statement of a closed month; copies ledger rows, never writes the ledger; one per month so a repeat returns the first, covered by invoice_test.go",
	"POST /v1/statements/:uuid/download-link":                                 "signs an expiring link, writes nothing",
	"PUT /v1/admin/invoice-settings":                                          "saves the shop's tax details for invoices, no balances; owner only, covered by invoice_test.go",
	"POST /v1/admin/invoices/:uuid/credit-note":                               "issues a credit note for a sale the ledger already reversed; writes only invoice rows; one per invoice so a repeat returns the first; covered by invoice_test.go",
	"POST /v1/admin/invoices/:uuid/download-link":                             "signs an expiring link, writes nothing",
	"POST /integration/v1/webhook-deliveries/:uuid/resend":                    "same re-send by API key with the webhooks:write scope, no balances; covered by webhooks_test.go",
	"POST /v1/support/tickets":                                                "opens a support ticket (a customer to the tenant, tenant staff to the platform), no balances; idempotent on the key, covered by support_test.go",
	"POST /v1/support/tickets/:uuid/replies":                                  "appends a reply to a support ticket, no balances; idempotent on the key, covered by support_test.go",
	"POST /v1/support/tickets/:uuid/status":                                   "moves a support ticket along its state machine, no balances; a repeat is a no-op, covered by support_test.go",
	"POST /v1/support/tickets/:uuid/escalate":                                 "copies chosen messages of a customer ticket into a new ticket to the platform, no balances; idempotent on the key, covered by support_test.go",
	"POST /platform/v1/support/tickets/:uuid/replies":                         "platform support answers a ticket raised to the platform, no balances; idempotent on the key, covered by support_test.go",
	"POST /platform/v1/support/tickets/:uuid/status":                          "platform support moves a ticket raised to the platform, no balances; a repeat is a no-op, covered by support_test.go",
	"POST /v1/admin/staff":                                                    "adds a staff account, a repeat is refused as taken, no balances; owner only, audited, covered by tenantadmin_test.go",
	"PATCH /v1/admin/staff/:uuid":                                             "changes an account's role, active flag or password, a repeat of role and flag changes nothing, no balances; owner only, audited, covered by tenantadmin_test.go",
	"POST /v1/admin/staff/:uuid/reset-totp":                                   "removes an account's authenticator, a repeat is refused, no balances; owner only, audited, covered by tenantadmin_test.go",
	"POST /v1/auth/staff/password":                                            "changes the caller's own password and ends their other sessions, no balances; covered by auth/password_change_test.go",
	"POST /v1/auth/staff/password/forgot":                                     "stores a reset request, no balances; covered by auth/password_reset_test.go",
	"POST /v1/auth/staff/password/reset":                                      "replaces a password with a single use token and ends sessions, no balances; covered by auth/password_reset_test.go",
}

// ledgerWriters are the packages that call ledger.Post or ledger.Reverse, with the test that replays each.
// A package listed here with a test that does not exist fails TestEveryLedgerWriterIsClassified.
var ledgerWriters = map[string]struct{ pkg, test string }{
	"counter":    {"internal/flowtest", "TestMoneyWritesAreIdempotent"},
	"withdrawal": {"internal/flowtest", "TestMoneyWritesAreIdempotent"},
	"sip":        {"internal/sip", "TestDebitHappyPathAndIdempotentRerun"},
	"purchase":   {"internal/flowtest", "TestMoneyWritesAreIdempotent"},
	"ledger":     {"internal/ledger", "TestReplayOfEveryPostingType"},
}

func TestEveryWriteRouteIsClassified(t *testing.T) {
	e := New(t)
	known := map[string]bool{}
	for _, r := range moneyRoutes {
		known[r.route] = true
	}
	// Router groups register their middleware under every method, so a route counts only when a method has
	// more entries on a path than QUERY, which nothing registers for real.
	count := map[string]int{}
	for _, r := range e.App.GetRoutes() {
		count[r.Method+" "+r.Path]++
	}
	registered := map[string]bool{}
	for k, n := range count {
		method, path, _ := strings.Cut(k, " ")
		switch method {
		case "POST", "PUT", "PATCH", "DELETE":
		default:
			continue
		}
		if n <= count["QUERY "+path] {
			continue
		}
		registered[k] = true
		if _, ok := readOnlyWrites[k]; !ok && !known[k] {
			t.Errorf("route %s changes state but is in neither moneyRoutes nor readOnlyWrites: add idempotency and replay coverage, or say why it moves no money", k)
		}
	}
	for _, r := range moneyRoutes {
		if !registered[r.route] {
			t.Errorf("moneyRoutes lists %s, which is not registered", r.route)
		}
	}
	for k := range readOnlyWrites {
		// The quote routes need a customer resolver and the webhook route a provider registry, which the harness lacks.
		if !registered[k] && k != "POST /v1/quotes" && k != "POST /webhooks/notifications/:provider" {
			t.Errorf("readOnlyWrites lists %s, which is not registered", k)
		}
	}
}

// TestEveryLedgerWriterIsClassified walks the source: any package outside the ledger that posts to or reverses in
// the ledger must be listed with a replay test that exists.
func TestEveryLedgerWriterIsClassified(t *testing.T) {
	root := filepath.Join("..", "..") // apps/api
	fset := token.NewFileSet()
	found := map[string]bool{}
	err := filepath.WalkDir(filepath.Join(root, "internal"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return err
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); ok && id.Name == "ledger" && (sel.Sel.Name == "Post" || sel.Sel.Name == "Reverse") {
				found[filepath.Base(filepath.Dir(path))] = true
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) < 3 {
		t.Fatalf("scan found only %v: the walker is broken", found)
	}
	for pkg := range found {
		w, ok := ledgerWriters[pkg]
		if !ok {
			t.Errorf("package %q writes the ledger and is not in ledgerWriters: add replay and concurrency coverage for it", pkg)
			continue
		}
		if !testExists(t, filepath.Join(root, w.pkg), w.test) {
			t.Errorf("ledgerWriters[%q] names %s in %s, which does not exist", pkg, w.test, w.pkg)
		}
	}
	for pkg, w := range ledgerWriters {
		if pkg != "ledger" && !found[pkg] {
			t.Errorf("ledgerWriters lists %q, which no longer writes the ledger", pkg)
		}
		if !testExists(t, filepath.Join(root, w.pkg), w.test) {
			t.Errorf("ledgerWriters[%q]: test %s is missing in %s", pkg, w.test, w.pkg)
		}
	}
}

func testExists(t *testing.T, dir, name string) bool {
	t.Helper()
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, dir, func(fi fs.FileInfo) bool { return strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range pkgs {
		for _, f := range p.Files {
			for _, d := range f.Decls {
				if fn, ok := d.(*ast.FuncDecl); ok && fn.Name.Name == name && fn.Recv == nil {
					return true
				}
			}
		}
	}
	return false
}

func okStatus(s int) bool { return s >= 200 && s < 300 }

func contains(list []int, v int) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// TestMoneyWritesAreIdempotent replays every money write: sequentially, then all at once after a first call, then
// all at once from the start in a fresh world, so the first state change itself is raced. It also replays as the
// other tenant. The ledger gains the same entries however often the request is sent.
func TestMoneyWritesAreIdempotent(t *testing.T) {
	for _, mr := range moneyRoutes {
		for _, mode := range []string{"sequential", "concurrent", "concurrent-from-start"} {
			t.Run(mr.route+"/"+mode, func(t *testing.T) {
				e := New(t)
				sc := mr.setup(t, e)
				before := e.Count(t, `SELECT count(*) FROM ledger_entries`)
				balanceBefore := e.Count(t, `SELECT COALESCE(SUM(quantity_mg),0)::int FROM ledger_entries`)
				call := func(other bool) Resp {
					t.Helper()
					r, err := sc.call(other)
					if err != nil {
						t.Fatal(err)
					}
					return r
				}

				var first Resp
				if mode != "concurrent-from-start" {
					first = call(false)
					if !okStatus(first.Status) {
						t.Fatalf("first call: %d %v", first.Status, first.Body)
					}
				}
				var answers []Resp
				if mode == "sequential" {
					for i := 0; i < 4; i++ {
						answers = append(answers, call(false))
					}
				} else {
					// The goroutines only send; every check runs here, on the test goroutine, after Wait.
					answers = make([]Resp, 12)
					errs := make([]error, len(answers))
					var wg sync.WaitGroup
					for i := range answers {
						wg.Add(1)
						go func() { defer wg.Done(); answers[i], errs[i] = sc.call(false) }()
					}
					wg.Wait()
					for i, err := range errs {
						if err != nil {
							t.Fatalf("call %d: %v", i, err)
						}
					}
				}
				if mode == "concurrent-from-start" {
					for _, a := range answers {
						if okStatus(a.Status) {
							first = a
							break
						}
					}
					if !okStatus(first.Status) {
						t.Fatalf("no call of %d succeeded: first answer %d %v", len(answers), answers[0].Status, answers[0].Body)
					}
				}
				for i, a := range answers {
					if !okStatus(a.Status) && !contains(mr.replayStatuses, a.Status) {
						t.Fatalf("replay %d: %d %v", i, a.Status, a.Body)
					}
					if !okStatus(a.Status) {
						continue
					}
					for _, id := range sc.ids {
						if a.Str(id) == "" || a.Str(id) != first.Str(id) {
							t.Fatalf("replay %d: %s %q, first %q", i, id, a.Str(id), first.Str(id))
						}
					}
				}
				if got := e.Count(t, `SELECT count(*) FROM ledger_entries`) - before; got != sc.entries {
					t.Fatalf("%d ledger entries written, want %d", got, sc.entries)
				}
				delta := e.Count(t, `SELECT COALESCE(SUM(quantity_mg),0)::int FROM ledger_entries`) - balanceBefore
				if sc.entries == 0 && delta != 0 {
					t.Fatalf("balance moved by %d without an entry", delta)
				}
				if sc.rows != "" {
					if got := e.Count(t, sc.rows); got != sc.wantRows {
						t.Fatalf("%q = %d, want %d", sc.rows, got, sc.wantRows)
					}
				}

				// The other tenant sending the same request finds nothing and changes nothing.
				entries := e.Count(t, `SELECT count(*) FROM ledger_entries`)
				txns := e.Count(t, `SELECT count(*) FROM transactions`)
				if x := call(true); okStatus(x.Status) {
					t.Fatalf("other tenant got %d %v", x.Status, x.Body)
				}
				if e.Count(t, `SELECT count(*) FROM ledger_entries`) != entries || e.Count(t, `SELECT count(*) FROM transactions`) != txns {
					t.Fatal("the other tenant's call wrote to the ledger")
				}
				if n := e.Count(t, `SELECT count(*) FROM ledger_entries l JOIN wallets w ON w.id = l.wallet_id WHERE w.tenant_id <> l.tenant_id`); n != 0 {
					t.Fatalf("%d entries sit in another tenant's wallet", n)
				}
			})
		}
	}
}

// TestMoneyRoutesAreWellFormed keeps the table honest: every row has a setup, a status list and a unique route.
func TestMoneyRoutesAreWellFormed(t *testing.T) {
	seen := map[string]bool{}
	for _, r := range moneyRoutes {
		if r.setup == nil || len(r.replayStatuses) == 0 || !strings.Contains(r.route, " /v1/") || seen[r.route] {
			t.Errorf("bad row %q", r.route)
		}
		seen[r.route] = true
	}
}

// TestRandomMoneyFlowsKeepWalletsEqualToLedger drives the real HTTP flows in a seeded random order: fund, ask for
// a withdrawal, complete or reject it, replay a step. The balance must equal what the answers imply and must never
// go below zero.
func TestRandomMoneyFlowsKeepWalletsEqualToLedger(t *testing.T) {
	seed := time0Seed(t)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("failed with seed %d: rerun with MONEY_SEED=%d", seed, seed)
		}
	})
	rng := rand.New(rand.NewSource(seed))
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	custs := []Session{e.Customer(t, e.A, "9876530101"), e.Customer(t, e.A, "9876530102")}
	want := map[string]int64{}
	steps := 40
	if testing.Short() {
		steps = 12
	}
	for step := 0; step < steps; step++ {
		c := custs[rng.Intn(len(custs))]
		metal := []string{"gold", "silver"}[rng.Intn(2)]
		w := c.UUID + "/" + metal
		switch rng.Intn(3) {
		case 0:
			paise := int64(60_000 * (1 + rng.Intn(20))) // whole tenths of a gram at the test rate
			want[w] += e.Fund(t, staff, c, metal, paise)
		default:
			qty := int64(100 * (1 + rng.Intn(30)))
			cr := e.Call(t, c, "POST", "/v1/withdrawals", Key("rw"), wd(metal, qty, "cash"))
			if want[w] < qty {
				if cr.Status == 201 {
					t.Fatalf("step %d: asked for %d mg of %d and the request was accepted", step, qty, want[w])
				}
				break
			}
			if cr.Status != 201 {
				t.Fatalf("step %d: %d %v", step, cr.Status, cr.Body)
			}
			base := "/v1/withdrawals/" + cr.Str("uuid")
			if rng.Intn(3) == 0 {
				if r := e.Call(t, staff, "POST", base+"/reject", "", map[string]any{"reason": "x"}); r.Status != 200 {
					t.Fatalf("step %d reject: %d %v", step, r.Status, r.Body)
				}
				break
			}
			e.Call(t, staff, "POST", base+"/accept", "", nil)
			for i := 0; i < 1+rng.Intn(3); i++ { // replays change nothing
				if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp")}); r.Status != 200 {
					t.Fatalf("step %d complete: %d %v", step, r.Status, r.Body)
				}
			}
			want[w] -= qty
		}
		for _, cc := range custs {
			for _, m := range []string{"gold", "silver"} {
				if got := e.BalanceMg(t, cc.UUID, m); got != want[cc.UUID+"/"+m] || got < 0 {
					t.Fatalf("step %d: %s/%s balance %d, model %d", step, cc.UUID, m, got, want[cc.UUID+"/"+m])
				}
			}
		}
	}
	if n := e.Count(t, `SELECT count(*) FROM (SELECT wallet_id FROM ledger_entries GROUP BY 1 HAVING SUM(quantity_mg) < 0) x`); n != 0 {
		t.Fatalf("%d wallets negative", n)
	}
	// Entries that exist are exactly the postings: funding and completed withdrawals, once each.
	if a, b := e.Count(t, `SELECT count(*) FROM ledger_entries`), e.Count(t, `SELECT count(*) FROM transactions`); a != b {
		t.Fatalf("%d entries for %d transactions", a, b)
	}
}

func time0Seed(t *testing.T) int64 {
	if s := os.Getenv("MONEY_SEED"); s != "" {
		v, err := strconv.ParseInt(s, 10, 64)
		if err != nil {
			t.Fatalf("MONEY_SEED: %v", err)
		}
		return v
	}
	return rand.Int63()
}
