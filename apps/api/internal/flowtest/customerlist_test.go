package flowtest_test

import (
	"context"
	"encoding/base64"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

const (
	custList = "/v1/admin/customers/list"
	custPath = "/v1/admin/customers/"
	txnList  = "/v1/admin/transactions"
)

// shopCustomer signs a customer in and gives them a name, an email and an address.
func shopCustomer(t *testing.T, e *flowtest.Env, tn testutil.Tenant, phone, first, last string) flowtest.Session {
	t.Helper()
	c := e.Customer(t, tn, phone)
	mustExec(t, e, `UPDATE customers SET first_name = $2, last_name = $3, email = 'who@example.test', address = '12 Temple Lane'
		WHERE uuid = $1::uuid`, c.UUID, first, last)
	return c
}

func mustExec(t *testing.T, e *flowtest.Env, sql string, args ...any) {
	t.Helper()
	if _, err := e.DB.Admin.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func listOf(t *testing.T, r flowtest.Resp) []map[string]any {
	t.Helper()
	raw, ok := r.Body["items"].([]any)
	if r.Status != 200 || !ok {
		t.Fatalf("list: %d %v", r.Status, r.Body)
	}
	out := make([]map[string]any, 0, len(raw))
	for _, it := range raw {
		out = append(out, it.(map[string]any))
	}
	return out
}

func uuidsOf(items []map[string]any) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it["uuid"].(string))
	}
	return out
}

func customers(t *testing.T, e *flowtest.Env, s flowtest.Session, filter map[string]any) []string {
	t.Helper()
	return uuidsOf(listOf(t, e.Call(t, s, http.MethodPost, custList, "", filter)))
}

// shop is a shop with one customer who has money, a plan and a redemption request.
type shop struct {
	owner, customer flowtest.Session
}

func seedShop(t *testing.T, e *flowtest.Env, tn testutil.Tenant, phone string) shop {
	t.Helper()
	owner := e.Staff(t, tn, "owner@"+tn.Domain, auth.RoleOwner)
	c := shopCustomer(t, e, tn, phone, "Asha", "Shah")
	e.Fund(t, owner, c, "gold", 600_000)
	if r := e.Call(t, c, http.MethodPost, "/v1/sips", flowtest.Key("sip"), map[string]any{"metal": "gold", "amount_paise": 100_000}); r.Status != 201 {
		t.Fatalf("sip: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, c, http.MethodPost, "/v1/withdrawals", flowtest.Key("wd"),
		map[string]any{"metal": "gold", "quantity_mg": 100, "payout_type": "coin"}); r.Status != 201 {
		t.Fatalf("withdrawal: %d %v", r.Status, r.Body)
	}
	return shop{owner: owner, customer: c}
}

func sections(uuid string) []string {
	return []string{custPath + uuid, custPath + uuid + "/balances", custPath + uuid + "/sips", custPath + uuid + "/withdrawals"}
}

func TestShopReadsItsCustomerAndWhatTheyHold(t *testing.T) {
	e := flowtest.New(t)
	a := seedShop(t, e, e.A, "9876500001")

	view := e.Call(t, a.owner, http.MethodGet, custPath+a.customer.UUID, "", nil)
	if view.Status != 200 || view.Str("name") != "Asha Shah" || view.Str("phone_masked") != "******0001" || view.Str("kyc_tier") != "full" ||
		view.Str("joined_at") == "" || view.Str("email") != "who@example.test" || view.Str("address") != "12 Temple Lane" {
		t.Fatalf("view: %d %v", view.Status, view.Body)
	}
	bal := e.Call(t, a.owner, http.MethodGet, custPath+a.customer.UUID+"/balances", "", nil)
	if bal.Status != 200 || bal.Int("gold_mg") != e.BalanceMg(t, a.customer.UUID, "gold") || bal.Int("gold_mg") <= 0 || bal.Int("silver_mg") != 0 {
		t.Fatalf("balances: %d %v", bal.Status, bal.Body)
	}
	plans := listOf(t, e.Call(t, a.owner, http.MethodGet, custPath+a.customer.UUID+"/sips", "", nil))
	if len(plans) != 1 || plans[0]["metal"] != "gold" || plans[0]["amount_paise"] != float64(100_000) || plans[0]["status"] != "active" {
		t.Fatalf("plans: %v", plans)
	}
	wds := listOf(t, e.Call(t, a.owner, http.MethodGet, custPath+a.customer.UUID+"/withdrawals", "", nil))
	if len(wds) != 1 || wds[0]["status"] != "requested" || wds[0]["quantity_mg"] != float64(100) || wds[0]["payout_type"] != "coin" {
		t.Fatalf("withdrawals: %v", wds)
	}
	for k := range wds[0] {
		if strings.Contains(k, "otp") {
			t.Fatalf("a withdrawal shows %s", k)
		}
	}
	txns := listOf(t, e.Call(t, a.owner, http.MethodGet, txnList+"?customer="+a.customer.UUID, "", nil))
	if len(txns) != 1 || txns[0]["type"] != "buy_counter" || txns[0]["metal"] != "gold" || txns[0]["amount_paise"] != float64(600_000) || txns[0]["reversed"] != false {
		t.Fatalf("transactions: %v", txns)
	}
	who := txns[0]["customer"].(map[string]any)
	if who["uuid"] != a.customer.UUID || who["name"] != "Asha Shah" || who["phone_masked"] != "******0001" {
		t.Fatalf("customer of the transaction: %v", who)
	}
	// Once its time runs out a request reads as expired, whether or not anything closed it.
	e.Clock.Advance(2 * time.Hour)
	wds = listOf(t, e.Call(t, a.owner, http.MethodGet, custPath+a.customer.UUID+"/withdrawals", "", nil))
	if wds[0]["status"] != "expired" {
		t.Fatalf("an overdue request: %v", wds[0])
	}
}

func TestAShopNeverSeesAnotherShopsCustomersOrTransactions(t *testing.T) {
	e := flowtest.New(t)
	a := seedShop(t, e, e.A, "9876500001")
	b := seedShop(t, e, e.B, "9876500001")

	if got := customers(t, e, a.owner, nil); !slices.Equal(got, []string{a.customer.UUID}) {
		t.Fatalf("shop A lists %v", got)
	}
	if got := customers(t, e, a.owner, map[string]any{"phone": "9876500001"}); !slices.Equal(got, []string{a.customer.UUID}) {
		t.Fatalf("shop A finds %v by phone", got)
	}
	all := listOf(t, e.Call(t, a.owner, http.MethodGet, txnList, "", nil))
	if len(all) != 1 || all[0]["customer"].(map[string]any)["uuid"] != a.customer.UUID {
		t.Fatalf("shop A's transactions: %v", all)
	}
	if got := listOf(t, e.Call(t, a.owner, http.MethodGet, txnList+"?customer="+b.customer.UUID, "", nil)); len(got) != 0 {
		t.Fatalf("shop A reads shop B's transactions: %v", got)
	}
	for _, path := range sections(b.customer.UUID) {
		if r := e.Call(t, a.owner, http.MethodGet, path, "", nil); r.Status != 404 || r.ErrCode() != "customer_not_found" {
			t.Errorf("GET %s from shop A: %d %v", path, r.Status, r.Body)
		}
	}
	if r := e.Call(t, a.owner, http.MethodPost, custPath+b.customer.UUID+"/phone", "", nil); r.Status != 404 {
		t.Errorf("shop B's number from shop A: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'customer_phone_viewed'`); n != 0 {
		t.Errorf("%d audit rows for a number that was not shown", n)
	}
	// A token of one shop is nobody at the other.
	for _, path := range append(sections(a.customer.UUID), txnList) {
		if r := e.CallTenant(t, e.B, a.owner.Token, http.MethodGet, path, "", nil); r.Status != 401 {
			t.Errorf("shop A's owner on shop B %s: %d", path, r.Status)
		}
	}
	for _, path := range []string{custPath + "not-a-uuid", custPath + "not-a-uuid/sips", custPath + "00000000-0000-7000-8000-000000000000/withdrawals"} {
		if r := e.Call(t, a.owner, http.MethodGet, path, "", nil); r.Status != 404 {
			t.Errorf("GET %s: %d %v", path, r.Status, r.Body)
		}
	}
}

func TestEachRoleSeesOnlyWhatWasDecided(t *testing.T) {
	e := flowtest.New(t)
	a := seedShop(t, e, e.A, "9876500001")
	accountant := e.Staff(t, e.A, "books@a.test", auth.RoleAccountant)
	counter := e.Staff(t, e.A, "till@a.test", auth.RoleCounterStaff)

	reads := append(sections(a.customer.UUID), txnList)
	phonePath := custPath + a.customer.UUID + "/phone"
	for _, path := range reads {
		for name, s := range map[string]flowtest.Session{"owner": a.owner, "accountant": accountant} {
			if r := e.Call(t, s, http.MethodGet, path, "", nil); r.Status != 200 {
				t.Errorf("%s GET %s: %d %v", name, path, r.Status, r.Body)
			}
		}
		for name, s := range map[string]flowtest.Session{"counter staff": counter, "the customer": a.customer} {
			if r := e.Call(t, s, http.MethodGet, path, "", nil); r.Status != 403 {
				t.Errorf("%s GET %s: %d", name, path, r.Status)
			}
		}
		if r := e.CallTenant(t, e.A, "", http.MethodGet, path, "", nil); r.Status != 401 {
			t.Errorf("anonymous GET %s: %d", path, r.Status)
		}
	}
	for name, s := range map[string]flowtest.Session{"counter staff": counter, "the customer": a.customer} {
		if r := e.Call(t, s, http.MethodPost, custList, "", nil); r.Status != 403 {
			t.Errorf("%s list: %d", name, r.Status)
		}
		if r := e.Call(t, s, http.MethodPost, phonePath, "", nil); r.Status != 403 {
			t.Errorf("%s phone: %d", name, r.Status)
		}
	}
	for _, path := range []string{custList, phonePath} {
		if r := e.CallTenant(t, e.A, "", http.MethodPost, path, "", nil); r.Status != 401 {
			t.Errorf("anonymous POST %s: %d", path, r.Status)
		}
	}
	// The counter keeps its own search, and the accountant does not gain it.
	if r := e.Call(t, counter, http.MethodPost, "/v1/admin/customers/search", "", map[string]any{"phone": "9876500001"}); r.Status != 200 {
		t.Errorf("counter search: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, accountant, http.MethodPost, "/v1/admin/customers/search", "", map[string]any{"phone": "9876500001"}); r.Status != 403 {
		t.Errorf("accountant on the counter search: %d", r.Status)
	}

	// Lists never hold a whole number, an email or an address, whoever reads them.
	for name, s := range map[string]flowtest.Session{"owner": a.owner, "accountant": accountant} {
		for what, r := range map[string]flowtest.Resp{
			"customers":    e.Call(t, s, http.MethodPost, custList, "", nil),
			"transactions": e.Call(t, s, http.MethodGet, txnList, "", nil),
		} {
			text := fmt.Sprint(r.Body)
			for _, secret := range []string{"9876500001", "who@example.test", "Temple"} {
				if strings.Contains(text, secret) {
					t.Errorf("%s: the list of %s holds %q", name, what, secret)
				}
			}
			if r.Header.Get("Cache-Control") != "no-store" {
				t.Errorf("%s: the list of %s may be cached", name, what)
			}
		}
	}
	view := e.Call(t, accountant, http.MethodGet, custPath+a.customer.UUID, "", nil)
	if view.Str("phone_masked") != "******0001" || view.Body["email"] != nil || view.Body["address"] != nil {
		t.Errorf("accountant's view: %v", view.Body)
	}
	if r := e.Call(t, accountant, http.MethodPost, phonePath, "", nil); r.Status != 403 || strings.Contains(fmt.Sprint(r.Body), "9876500001") {
		t.Errorf("accountant and the full number: %d %v", r.Status, r.Body)
	}
}

func TestTheFullPhoneNumberIsAuditedEveryTime(t *testing.T) {
	e := flowtest.New(t)
	a := seedShop(t, e, e.A, "9876500001")
	path := custPath + a.customer.UUID + "/phone"
	rows := func() int {
		return e.Count(t, `SELECT count(*) FROM audit_logs al JOIN customers c ON c.id = al.entity_id AND c.uuid = $1::uuid
			JOIN staff_users s ON s.id = al.actor_id AND s.uuid = $2::uuid
			WHERE al.tenant_id = $3 AND al.action = 'customer_phone_viewed' AND al.entity = 'customer' AND al.actor_type = 'staff'
			AND COALESCE(al.detail::text, '') NOT LIKE '%9876500001%'`, a.customer.UUID, a.owner.UUID, e.A.ID)
	}
	// The page itself shows no number and records nothing.
	if r := e.Call(t, a.owner, http.MethodGet, custPath+a.customer.UUID, "", nil); strings.Contains(fmt.Sprint(r.Body), "9876500001") || rows() != 0 {
		t.Fatalf("the page: %v, %d audit rows", r.Body, rows())
	}
	for i := 1; i <= 2; i++ {
		r := e.Call(t, a.owner, http.MethodPost, path, "", nil)
		if r.Status != 200 || r.Str("phone") != "9876500001" || r.Header.Get("Cache-Control") != "no-store" {
			t.Fatalf("reveal: %d %v", r.Status, r.Body)
		}
		if n := rows(); n != i {
			t.Fatalf("audit rows after %d reveals: %d", i, n)
		}
	}
	// When the audit row cannot be written, no number comes back.
	mustExec(t, e, `ALTER TABLE audit_logs ADD CONSTRAINT no_reveal CHECK (action <> 'customer_phone_viewed') NOT VALID`)
	if r := e.Call(t, a.owner, http.MethodPost, path, "", nil); r.Status != 500 || strings.Contains(fmt.Sprint(r.Body), "9876500001") {
		t.Fatalf("reveal without an audit row: %d %v", r.Status, r.Body)
	}
}

func TestImpersonationReadsTheListsButNotTheFullNumber(t *testing.T) {
	e := flowtest.New(t)
	a := seedShop(t, e, e.A, "9876500001")
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	token, _ := impersonate(t, e, god, e.A)

	if r := e.CallTenant(t, e.A, token, http.MethodPost, custList, "", nil); r.Status != 200 {
		t.Errorf("list while impersonating: %d %v", r.Status, r.Body)
	}
	for _, path := range append(sections(a.customer.UUID), txnList) {
		if r := e.CallTenant(t, e.A, token, http.MethodGet, path, "", nil); r.Status != 200 {
			t.Errorf("GET %s while impersonating: %d %v", path, r.Status, r.Body)
		}
	}
	r := e.CallTenant(t, e.A, token, http.MethodPost, custPath+a.customer.UUID+"/phone", "", nil)
	if r.Status != 403 || r.ErrCode() != "forbidden" || strings.Contains(fmt.Sprint(r.Body), "9876500001") {
		t.Errorf("full number while impersonating: %d %v", r.Status, r.Body)
	}
	// The service refuses it too, for a caller that does not come through the route.
	ctx := db.WithOperator(e.Ctx(e.A), db.Operator{Kind: db.OperatorImpersonation, ID: 1})
	if phone, err := e.Auth.CustomerPhone(ctx, a.owner.Principal, a.customer.UUID, auth.Meta{}); err == nil || phone != "" {
		t.Errorf("service: %q %v", phone, err)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'customer_phone_viewed'`); n != 0 {
		t.Errorf("%d reveals by an impersonation", n)
	}
}

// pages reads a list page by page, calling between after each page but the last.
func pages(t *testing.T, fetch func(cursor string) flowtest.Resp, between func(page int)) []string {
	t.Helper()
	var seen []string
	cursor := ""
	for page := 0; page < 30; page++ {
		r := fetch(cursor)
		seen = append(seen, uuidsOf(listOf(t, r))...)
		next, _ := r.Body["next_cursor"].(string)
		if next == "" {
			return seen
		}
		raw, err := base64.RawURLEncoding.DecodeString(next)
		if _, last, ok := strings.Cut(string(raw), "|"); err != nil || !ok || last != seen[len(seen)-1] {
			t.Fatalf("the cursor must name the last row by its public uuid: %q", next)
		}
		cursor = next
		between(page)
	}
	t.Fatal("the pages never end")
	return nil
}

func sameRows(t *testing.T, what string, got, want []string) {
	t.Helper()
	g, w := slices.Clone(got), slices.Clone(want)
	slices.Sort(g)
	slices.Sort(w)
	if !slices.Equal(g, w) {
		t.Errorf("%s: pages gave %v, want each of %v once", what, got, want)
	}
}

func TestPagesNeitherRepeatNorSkipWhileRowsArrive(t *testing.T) {
	e := flowtest.New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	var first []flowtest.Session
	for i := 0; i < 5; i++ {
		first = append(first, shopCustomer(t, e, e.A, fmt.Sprintf("98765100%02d", i), "Old", "Customer"))
	}
	var want []string
	for _, c := range first {
		want = append(want, c.UUID)
	}
	// Three of them joined at the very same instant, so the order has to be settled by the uuid.
	for _, c := range first[1:4] {
		mustExec(t, e, `UPDATE customers SET created_at = '2026-03-04T05:06:07Z' WHERE uuid = $1::uuid`, c.UUID)
	}
	got := pages(t, func(cursor string) flowtest.Resp {
		return e.Call(t, owner, http.MethodPost, custList, "", map[string]any{"limit": 2, "cursor": cursor})
	}, func(page int) {
		mustExec(t, e, `INSERT INTO customers (tenant_id, phone) VALUES ($1, $2)`, e.A.ID, fmt.Sprintf("98765200%02d", page))
	})
	sameRows(t, "customers", got, want)

	c := first[0]
	for i := 0; i < 5; i++ {
		e.Fund(t, owner, c, "gold", 100_000)
	}
	ids := func() []string {
		rows, err := e.DB.Admin.Query(context.Background(), `SELECT uuid::text FROM transactions WHERE tenant_id = $1`, e.A.ID)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatal(err)
			}
			out = append(out, s)
		}
		return out
	}
	want = ids()
	mustExec(t, e, `UPDATE transactions SET created_at = '2026-03-04T05:06:07Z' WHERE uuid = ANY($1::uuid[])`, want[1:4])
	// A movement is stamped with the service's clock, which stands still here: what arrives must be later, as it is for real.
	got = pages(t, func(cursor string) flowtest.Resp {
		return e.Call(t, owner, http.MethodGet, txnList+"?limit=2&cursor="+cursor, "", nil)
	}, func(int) {
		e.Clock.Advance(time.Second)
		e.Fund(t, owner, c, "gold", 100_000)
	})
	sameRows(t, "transactions", got, want)

	// Plans and requests of one customer page the same way.
	for i := 0; i < 3; i++ {
		if r := e.Call(t, c, http.MethodPost, "/v1/sips", flowtest.Key("sip"), map[string]any{"metal": "gold", "amount_paise": 100_000}); r.Status != 201 {
			t.Fatalf("sip: %d %v", r.Status, r.Body)
		}
		e.Clock.Advance(time.Second)
		if r := e.Call(t, c, http.MethodPost, "/v1/withdrawals", flowtest.Key("wd"),
			map[string]any{"metal": "gold", "quantity_mg": 10, "payout_type": "coin"}); r.Status != 201 {
			t.Fatalf("withdrawal: %d %v", r.Status, r.Body)
		}
	}
	for _, section := range []string{"sips", "withdrawals"} {
		path := custPath + c.UUID + "/" + section
		all := uuidsOf(listOf(t, e.Call(t, owner, http.MethodGet, path, "", nil)))
		if len(all) != 3 {
			t.Fatalf("%s: %v", section, all)
		}
		got := pages(t, func(cursor string) flowtest.Resp {
			return e.Call(t, owner, http.MethodGet, path+"?limit=1&cursor="+cursor, "", nil)
		}, func(int) {})
		if !slices.Equal(got, all) {
			t.Errorf("%s: pages gave %v, want %v", section, got, all)
		}
	}
}

func TestAnInvalidCursorIsRefused(t *testing.T) {
	e := flowtest.New(t)
	a := seedShop(t, e, e.A, "9876500001")
	for _, bad := range []string{"1", "not-a-cursor", base64.RawURLEncoding.EncodeToString([]byte("1|x")),
		base64.RawURLEncoding.EncodeToString([]byte("9223372036854775807|" + a.customer.UUID))} {
		for name, r := range map[string]flowtest.Resp{
			"customers":    e.Call(t, a.owner, http.MethodPost, custList, "", map[string]any{"cursor": bad}),
			"transactions": e.Call(t, a.owner, http.MethodGet, txnList+"?cursor="+bad, "", nil),
			"sips":         e.Call(t, a.owner, http.MethodGet, custPath+a.customer.UUID+"/sips?cursor="+bad, "", nil),
			"withdrawals":  e.Call(t, a.owner, http.MethodGet, custPath+a.customer.UUID+"/withdrawals?cursor="+bad, "", nil),
		} {
			if r.Status != 400 || r.ErrCode() != "bad_cursor" {
				t.Errorf("%s with cursor %q: %d %v", name, bad, r.Status, r.Body)
			}
		}
	}
}

func TestCustomerListFilters(t *testing.T) {
	e := flowtest.New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	asha := shopCustomer(t, e, e.A, "9876500001", "Asha", "Shah")
	ravi := shopCustomer(t, e, e.A, "9876500002", "Ravi", "Kumar")
	mustExec(t, e, `UPDATE customers SET kyc_tier = 'none' WHERE uuid = $1::uuid`, ravi.UUID)
	// 00:10 on 5 March in India is still 4 March in UTC.
	mustExec(t, e, `UPDATE customers SET created_at = '2026-03-04T18:40:00Z' WHERE uuid = $1::uuid`, asha.UUID)
	mustExec(t, e, `UPDATE customers SET created_at = '2026-03-04T18:20:00Z' WHERE uuid = $1::uuid`, ravi.UUID)

	for _, c := range []struct {
		name   string
		filter map[string]any
		want   []string
	}{
		{"none", nil, []string{asha.UUID, ravi.UUID}},
		{"part of a name, any case", map[string]any{"name": "  sHa  "}, []string{asha.UUID}},
		{"first and last name", map[string]any{"name": "ravi   kumar"}, []string{ravi.UUID}},
		{"a pattern is just text", map[string]any{"name": "%"}, []string{}},
		{"exact phone", map[string]any{"phone": "+91 98765-00002"}, []string{ravi.UUID}},
		{"a phone nobody has", map[string]any{"phone": "9876500009"}, []string{}},
		{"tier", map[string]any{"kyc_tier": "none"}, []string{ravi.UUID}},
		{"joined on an India day", map[string]any{"joined_from": "2026-03-05", "joined_to": "2026-03-05"}, []string{asha.UUID}},
		{"joined up to a day", map[string]any{"joined_to": "2026-03-04"}, []string{ravi.UUID}},
	} {
		if got := customers(t, e, owner, c.filter); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	for _, bad := range []map[string]any{{"phone": "98765"}, {"kyc_tier": "half"}, {"joined_from": "5 March"},
		{"joined_from": "2026-03-05", "joined_to": "2026-03-04"}, {"name": strings.Repeat("a", 101)}} {
		if r := e.Call(t, owner, http.MethodPost, custList, "", bad); r.Status != 400 {
			t.Errorf("filter %v: %d %v", bad, r.Status, r.Body)
		}
	}
}

// A phone filter answers the question "does this number belong to a customer", so it is limited and audited like the
// counter's search: a masked number cannot be found again by trying.
func TestThePhoneFilterIsLimitedAndAudited(t *testing.T) {
	e := flowtest.New(t)
	accountant := e.Staff(t, e.A, "books@a.test", auth.RoleAccountant)
	shopCustomer(t, e, e.A, "9876500001", "Asha", "Shah")
	blocked := 0
	for i := 0; i < 200; i++ {
		r := e.Call(t, accountant, http.MethodPost, custList, "", map[string]any{"phone": fmt.Sprintf("98765%05d", i)})
		if r.Status == 429 {
			blocked = i
			break
		}
		if r.Status != 200 {
			t.Fatalf("lookup %d: %d %v", i, r.Status, r.Body)
		}
	}
	if blocked == 0 {
		t.Fatal("phone lookups are not limited")
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'customer_search' AND detail->>'phone' LIKE '******%'`); n != blocked {
		t.Errorf("%d audit rows for %d lookups", n, blocked)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'customer_search_blocked'`); n != 1 {
		t.Errorf("%d rows for the refused lookup", n)
	}
	// One of those numbers exists: that lookup, and no other, is recorded against its customer.
	if n := e.Count(t, `SELECT count(*) FROM audit_logs a JOIN customers c ON c.id = a.entity_id AND a.entity = 'customer'
		WHERE a.action = 'customer_search' AND a.detail->>'found' = 'true' AND c.phone = '9876500001'`); n != 1 {
		t.Errorf("%d rows name the customer that was found", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'customer_search' AND entity_id IS NOT NULL
		AND entity = 'customer'`); n != 1 {
		t.Errorf("%d lookups name a customer", n)
	}
	// Reading the list without a phone is not limited.
	if r := e.Call(t, accountant, http.MethodPost, custList, "", nil); r.Status != 200 {
		t.Errorf("list: %d %v", r.Status, r.Body)
	}
}

func TestTransactionListFilters(t *testing.T) {
	e := flowtest.New(t)
	a := seedShop(t, e, e.A, "9876500001")
	e.Clock.Advance(time.Second)
	e.Fund(t, a.owner, a.customer, "silver", 600_000)
	all := listOf(t, e.Call(t, a.owner, http.MethodGet, txnList, "", nil))
	if len(all) != 2 || all[0]["metal"] != "silver" || all[1]["metal"] != "gold" {
		t.Fatalf("newest first: %v", all)
	}
	silver, gold := all[0]["uuid"].(string), all[1]["uuid"].(string)
	mustExec(t, e, `UPDATE transactions SET created_at = '2026-03-04T18:20:00Z' WHERE uuid = $1::uuid`, gold)
	mustExec(t, e, `UPDATE transactions SET created_at = '2026-03-04T18:40:00Z' WHERE uuid = $1::uuid`, silver)
	// The owner takes the silver credit back: the list says so.
	if r := e.Call(t, a.owner, http.MethodPost, txnList+"/"+silver+"/reverse", flowtest.Key("rev"), map[string]any{"reason": "wrong customer"}); r.Status != 200 && r.Status != 201 {
		t.Fatalf("reverse: %d %v", r.Status, r.Body)
	}
	for query, want := range map[string][]string{
		"?metal=gold":                                    {gold},
		"?metal=silver":                                  {silver},
		"?type=buy_counter":                              {silver, gold},
		"?type=sip_buy":                                  {},
		"?type=withdrawal":                               {},
		"?from=2026-03-05&to=2026-03-05":                 {silver},
		"?to=2026-03-04":                                 {gold},
		"?from=2026-03-06":                               {},
		"?to=2026-03-04&metal=silver":                    {},
		"?customer=" + a.customer.UUID:                   {silver, gold},
		"?customer=00000000-0000-0000-0000-000000000000": {},
	} {
		if got := uuidsOf(listOf(t, e.Call(t, a.owner, http.MethodGet, txnList+query, "", nil))); !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", query, got, want)
		}
	}
	for _, it := range listOf(t, e.Call(t, a.owner, http.MethodGet, txnList, "", nil)) {
		if it["reversed"] != (it["uuid"] == silver) {
			t.Errorf("reversed: %v", it)
		}
	}
	for _, bad := range []string{"?type=refund", "?metal=platinum", "?from=yesterday", "?from=2026-03-05&to=2026-03-04"} {
		if r := e.Call(t, a.owner, http.MethodGet, txnList+bad, "", nil); r.Status != 400 || r.ErrCode() != "bad_request" {
			t.Errorf("%s: %d %v", bad, r.Status, r.Body)
		}
	}
}
