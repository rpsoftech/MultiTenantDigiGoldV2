package flowtest

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/invoice"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// invoiceWorld is a shop with GST on, an owner and (optionally) the invoice details saved.
type invoiceWorld struct {
	e     *Env
	owner Session
}

func newInvoiceWorld(t *testing.T, saveProfile bool) invoiceWorld {
	t.Helper()
	e := New(t)
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE pricing_settings SET gst_enabled = true, gst_bps = 300 WHERE tenant_id = $1`, e.A.ID); err != nil {
		t.Fatal(err)
	}
	w := invoiceWorld{e: e, owner: e.Staff(t, e.A, "o@a.test", "owner")}
	if saveProfile {
		w.saveProfile(t, "SHA", "27ABCDE1234F1Z5")
	}
	return w
}

func (w invoiceWorld) saveProfile(t *testing.T, prefix, gstin string) {
	t.Helper()
	r := w.e.Call(t, w.owner, "PUT", "/v1/admin/invoice-settings", "", map[string]any{"legal_name": "Shop Jewellers", "gstin": gstin,
		"state_code": gstin[:2], "address": "1 Main Road, Pune", "invoice_prefix": prefix})
	if r.Status != 200 {
		t.Fatalf("save profile: %d %v", r.Status, r.Body)
	}
}

var staffSeq int

// customer signs a customer in and gives them the name an invoice needs.
func (w invoiceWorld) customer(t *testing.T, tn testutil.Tenant, phone string) Session {
	t.Helper()
	c := w.e.Customer(t, tn, phone)
	if r := w.e.Call(t, c, "PUT", "/v1/profile", "", map[string]any{"first_name": "Asha", "last_name": "Patil"}); r.Status != 200 {
		t.Fatalf("save the customer's name: %d %v", r.Status, r.Body)
	}
	return c
}

// buy makes a counter purchase worth amount paise for the customer and returns its transaction uuid.
func (w invoiceWorld) buy(t *testing.T, cust Session, amount int64) string {
	t.Helper()
	staffSeq++
	staff := w.e.Staff(t, cust.Tenant, fmt.Sprintf("cs%d@x.test", staffSeq), "counter_staff")
	w.e.Fund(t, staff, cust, "gold", amount)
	return w.lastTxn(t, cust)
}

func (w invoiceWorld) lastTxn(t *testing.T, cust Session) string {
	t.Helper()
	var id string
	if err := w.e.DB.Admin.QueryRow(context.Background(),
		`SELECT t.uuid::text FROM transactions t JOIN customers c ON c.id = t.customer_id WHERE c.uuid = $1::uuid ORDER BY t.id DESC LIMIT 1`, cust.UUID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (w invoiceWorld) issue(t *testing.T, cust Session, txn string) Resp {
	t.Helper()
	return w.e.Call(t, cust, "POST", "/v1/invoices", "", map[string]any{"transaction_uuid": txn})
}

// reverse appends the reversing ledger entry of a sale, the way the ledger corrects a mistake.
func (w invoiceWorld) reverse(t *testing.T, tn testutil.Tenant, txn string) {
	t.Helper()
	var entry string
	if err := w.e.DB.Admin.QueryRow(context.Background(),
		`SELECT l.uuid::text FROM ledger_entries l JOIN transactions t ON t.id = l.transaction_id WHERE t.uuid = $1::uuid AND l.reverses_entry_id IS NULL`, txn).Scan(&entry); err != nil {
		t.Fatal(err)
	}
	err := w.e.DB.App.WithTenantTx(w.e.Ctx(tn), func(ctx context.Context, tx pgx.Tx) error {
		_, err := ledger.Reverse(ctx, tx, entry, w.e.Clock.Now())
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// fetch reads a link without signing in, the way a browser follows it.
func (e *Env) fetch(t *testing.T, tn testutil.Tenant, path string) (int, string, []byte) {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	req.Host = tn.Domain
	resp, err := e.App.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Content-Type"), b
}

func invItems(r Resp) []any { v, _ := r.Body["items"].([]any); return v }

func TestInvoiceForAPurchaseWithGST(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	cust := w.customer(t, e.A, "9876500101")
	txn := w.buy(t, cust, 103_000)

	r := w.issue(t, cust, txn)
	if r.Status != 201 {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	fy := invoice.FiscalYear(e.Clock.Now())
	if r.Str("number") != "SHA/"+fy+"/000001" || r.Str("kind") != "invoice" || r.Str("transaction_uuid") != txn {
		t.Fatalf("%v", r.Body)
	}
	if r.Int("total_paise") != 103_000 || r.Int("gross_paise") != 103_000 || r.Int("discount_paise") != 0 || r.Str("hsn_code") != "7108" {
		t.Fatalf("%v", r.Body)
	}
	tax := r.Body["tax"].(map[string]any)
	if tax["gst_bps"].(float64) != 300 || tax["taxable_paise"].(float64) != 100_000 || tax["cgst_paise"].(float64) != 1_500 || tax["sgst_paise"].(float64) != 1_500 || tax["igst_paise"].(float64) != 0 {
		t.Fatalf("%v", tax)
	}
	if seller := r.Body["seller"].(map[string]any); seller["gstin"] != "27ABCDE1234F1Z5" || seller["state_code"] != "27" {
		t.Fatalf("%v", seller)
	}
	// The quantity is what the ledger credited, and the price is the server's.
	if r.Int("quantity_mg") != e.BalanceMg(t, cust.UUID, "gold") {
		t.Fatalf("quantity %d, balance %d", r.Int("quantity_mg"), e.BalanceMg(t, cust.UUID, "gold"))
	}

	// Asking again returns the same invoice and takes no new number.
	again := w.issue(t, cust, txn)
	if again.Status != 200 || again.Str("uuid") != r.Str("uuid") || again.Str("number") != r.Str("number") {
		t.Fatalf("replay %d %v", again.Status, again.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM invoices`); n != 1 {
		t.Fatalf("%d invoices", n)
	}
	if n := e.Count(t, `SELECT last_seq FROM invoice_counters WHERE series = 'invoice'`); n != 1 {
		t.Fatalf("counter %d", n)
	}

	// The customer reads it back, alone and in the list; the shop sees it too.
	if got := e.Call(t, cust, "GET", "/v1/invoices/"+r.Str("uuid"), "", nil); got.Status != 200 || got.Str("number") != r.Str("number") {
		t.Fatalf("%d %v", got.Status, got.Body)
	}
	if list := e.Call(t, cust, "GET", "/v1/invoices", "", nil); list.Status != 200 || len(invItems(list)) != 1 {
		t.Fatalf("%d %v", list.Status, list.Body)
	}
	if adm := e.Call(t, w.owner, "GET", "/v1/admin/invoices/"+r.Str("uuid"), "", nil); adm.Status != 200 {
		t.Fatalf("%d %v", adm.Status, adm.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'invoice.issued'`); n != 1 {
		t.Fatalf("%d audit rows", n)
	}
}

func TestInvoiceKeepsTheSellerDetailsItWasIssuedWith(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	cust := w.customer(t, e.A, "9876500102")
	first := w.issue(t, cust, w.buy(t, cust, 51_500))
	w.saveProfile(t, "NEW", "29ABCDE1234F1Z5")
	if got := e.Call(t, cust, "GET", "/v1/invoices/"+first.Str("uuid"), "", nil); got.Body["seller"].(map[string]any)["gstin"] != "27ABCDE1234F1Z5" || got.Str("number") != first.Str("number") {
		t.Fatalf("an issued invoice changed: %v", got.Body)
	}
	second := w.issue(t, cust, w.buy(t, cust, 51_500))
	fy := invoice.FiscalYear(e.Clock.Now())
	if second.Str("number") != "NEW/"+fy+"/000002" || second.Body["seller"].(map[string]any)["state_code"] != "29" {
		t.Fatalf("%v", second.Body)
	}
}

func TestInvoiceShowsTheCounterDiscount(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	cust := w.customer(t, e.A, "9876500103")
	cr := e.Call(t, w.owner, "POST", "/v1/counter/credits", Key("d"), credit(cust, "gold", 103_000, 3_000))
	code, _ := e.Notify.LastCode()
	if cf := e.Call(t, w.owner, "POST", "/v1/counter/credits/"+cr.Str("uuid")+"/confirm", "", map[string]any{"otp": code.OTP}); cf.Status != 200 {
		t.Fatalf("%d %v", cf.Status, cf.Body)
	}
	r := w.issue(t, cust, w.lastTxn(t, cust))
	if r.Status != 201 || r.Int("gross_paise") != 103_000 || r.Int("discount_paise") != 3_000 || r.Int("total_paise") != 100_000 {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	tax := r.Body["tax"].(map[string]any)
	// Tax is worked out on what the customer paid: 100000 at 3% is 97087 taxable and 2913 tax.
	if tax["taxable_paise"].(float64) != 97_087 || tax["taxable_paise"].(float64)+tax["cgst_paise"].(float64)+tax["sgst_paise"].(float64) != 100_000 {
		t.Fatalf("%v", tax)
	}
}

func TestInvoiceNeedsTheShopDetails(t *testing.T) {
	w := newInvoiceWorld(t, false)
	e := w.e
	cust := w.customer(t, e.A, "9876500104")
	txn := w.buy(t, cust, 103_000)
	if r := w.issue(t, cust, txn); r.Status != 422 || r.ErrCode() != "invoice_not_configured" {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	// A refused issue takes no number and leaves no row.
	if e.Count(t, `SELECT count(*) FROM invoices`) != 0 || e.Count(t, `SELECT count(*) FROM invoice_counters`) != 0 {
		t.Fatal("a refused invoice left a trace")
	}
	if got := e.Call(t, w.owner, "GET", "/v1/admin/invoice-settings", "", nil); got.Status != 404 {
		t.Fatalf("%d", got.Status)
	}
	w.saveProfile(t, "SHA", "27ABCDE1234F1Z5")
	if r := w.issue(t, cust, txn); r.Status != 201 || !strings.HasSuffix(r.Str("number"), "/000001") {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
}

func TestInvoiceRefusesWhatIsNotAPurchase(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	cust := w.customer(t, e.A, "9876500105")
	other := w.customer(t, e.A, "9876500106")
	txn := w.buy(t, cust, 103_000)

	if r := w.issue(t, cust, "not-a-uuid"); r.Status != 400 {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	if r := w.issue(t, cust, "018f0000-0000-7000-8000-000000000000"); r.Status != 404 {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	if r := e.Call(t, cust, "POST", "/v1/invoices", "", map[string]any{}); r.Status != 400 {
		t.Fatalf("%d", r.Status)
	}
	// Another customer's purchase looks like a purchase that does not exist.
	if r := w.issue(t, other, txn); r.Status != 404 {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	// A purchase the ledger already reversed has no invoice.
	w.reverse(t, e.A, txn)
	if r := w.issue(t, cust, txn); r.Status != 422 || r.ErrCode() != "not_invoiceable" {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	if e.Count(t, `SELECT count(*) FROM invoices`) != 0 {
		t.Fatal("an invoice was written")
	}
	// Staff cannot use the customer route, and signed out callers get nothing.
	if r := e.Call(t, w.owner, "POST", "/v1/invoices", "", map[string]any{"transaction_uuid": txn}); r.Status != 403 && r.Status != 401 {
		t.Fatalf("%d", r.Status)
	}
	if r := e.CallTenant(t, e.A, "", "POST", "/v1/invoices", "", map[string]any{"transaction_uuid": txn}); r.Status != 401 {
		t.Fatalf("%d", r.Status)
	}
}

func TestInvoiceNumbersHaveNoGapsUnderConcurrency(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	const n = 8
	type sale struct {
		cust Session
		txn  string
	}
	sales := make([]sale, n)
	for i := range sales {
		c := w.customer(t, e.A, fmt.Sprintf("98765002%d0", i))
		sales[i] = sale{c, w.buy(t, c, 103_000)}
	}
	var wg sync.WaitGroup
	errs := make(chan error, 2*n)
	// Every sale is asked for twice at the same moment: two requests per sale race for the same number.
	for _, s := range sales {
		for range 2 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r, err := e.TryCall(s.cust, "POST", "/v1/invoices", "", map[string]any{"transaction_uuid": s.txn})
				if err == nil && r.Status != 200 && r.Status != 201 {
					err = fmt.Errorf("unexpected answer %d %v", r.Status, r.Body)
				}
				errs <- err
			}()
		}
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if got := e.Count(t, `SELECT count(*) FROM invoices`); got != n {
		t.Fatalf("%d invoices for %d sales", got, n)
	}
	// 1..n with no gap and no repeat.
	if got := e.Count(t, `SELECT count(DISTINCT seq) FROM invoices WHERE seq BETWEEN 1 AND $1`, n); got != n {
		t.Fatalf("%d distinct serials in 1..%d", got, n)
	}
	if got := e.Count(t, `SELECT last_seq FROM invoice_counters WHERE series = 'invoice'`); got != n {
		t.Fatalf("counter %d", got)
	}
}

func TestInvoiceSeriesRestartsEachFinancialYear(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	// 31 March 2027, 23:00 India time, then 01:00 on 1 April. The clock moves first so the sign in is not a year old.
	e.Clock.Set(time.Date(2027, 3, 31, 17, 30, 0, 0, time.UTC))
	cust := w.customer(t, e.A, "9876500301")
	a := w.issue(t, cust, w.buy(t, cust, 51_500))
	e.Clock.Set(time.Date(2027, 3, 31, 19, 30, 0, 0, time.UTC))
	b := w.issue(t, cust, w.buy(t, cust, 51_500))
	if a.Str("number") != "SHA/2627/000001" || b.Str("number") != "SHA/2728/000001" {
		t.Fatalf("%d %v / %d %v", a.Status, a.Body, b.Status, b.Body)
	}
	if a.Str("fiscal_year") != "2627" || b.Str("fiscal_year") != "2728" {
		t.Fatal("fiscal year")
	}
}

func TestInvoicesNeverCrossTenants(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	custA := w.customer(t, e.A, "9876500401")
	custB := w.customer(t, e.B, "9876500401")
	ownerB := e.Staff(t, e.B, "o@b.test", "owner")
	txnA := w.buy(t, custA, 103_000)
	inv := w.issue(t, custA, txnA)

	// Shop B cannot reach shop A's sale or document by any route.
	if r := e.CallTenant(t, e.B, custB.Token, "POST", "/v1/invoices", "", map[string]any{"transaction_uuid": txnA}); r.Status != 404 {
		t.Fatalf("issue across tenants: %d %v", r.Status, r.Body)
	}
	if r := e.CallTenant(t, e.B, custB.Token, "GET", "/v1/invoices/"+inv.Str("uuid"), "", nil); r.Status != 404 {
		t.Fatalf("read across tenants: %d", r.Status)
	}
	if r := e.CallTenant(t, e.B, ownerB.Token, "GET", "/v1/admin/invoices/"+inv.Str("uuid"), "", nil); r.Status != 404 {
		t.Fatalf("admin read across tenants: %d", r.Status)
	}
	if r := e.CallTenant(t, e.B, ownerB.Token, "POST", "/v1/admin/invoices/"+inv.Str("uuid")+"/credit-note", "", nil); r.Status != 404 {
		t.Fatalf("credit note across tenants: %d", r.Status)
	}
	if r := e.CallTenant(t, e.B, ownerB.Token, "POST", "/v1/admin/invoices/"+inv.Str("uuid")+"/download-link", "", nil); r.Status != 404 {
		t.Fatalf("link across tenants: %d", r.Status)
	}
	if list := e.CallTenant(t, e.B, ownerB.Token, "GET", "/v1/admin/invoices", "", nil); list.Status != 200 || len(invItems(list)) != 0 {
		t.Fatalf("%d %v", list.Status, list.Body)
	}
	if r := e.CallTenant(t, e.B, ownerB.Token, "GET", "/v1/admin/invoice-settings", "", nil); r.Status != 404 {
		t.Fatalf("settings leaked: %d", r.Status)
	}

	// A link of shop A is worthless on shop B's domain, even though it is signed.
	link := e.Call(t, custA, "POST", "/v1/invoices/"+inv.Str("uuid")+"/download-link", "", nil)
	if link.Status != 200 {
		t.Fatalf("%d %v", link.Status, link.Body)
	}
	if code, _, _ := e.fetch(t, e.B, link.Str("url")); code != 404 {
		t.Fatalf("link on another shop: %d", code)
	}
	// Row level security holds underneath: shop B's own transaction sees none of A's rows.
	err := e.DB.App.WithTenantTx(e.Ctx(e.B), func(ctx context.Context, tx pgx.Tx) error {
		for _, table := range []string{"invoices", "invoice_counters", "invoice_profiles", "statements", "statement_lines"} {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n); err != nil || n != 0 {
				t.Errorf("tenant B sees %d rows of %s (%v)", n, table, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestACustomerSeesOnlyTheirOwnInvoices(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	c1, c2 := w.customer(t, e.A, "9876500501"), w.customer(t, e.A, "9876500502")
	i1 := w.issue(t, c1, w.buy(t, c1, 51_500))
	i2 := w.issue(t, c2, w.buy(t, c2, 51_500))
	if r := e.Call(t, c2, "GET", "/v1/invoices/"+i1.Str("uuid"), "", nil); r.Status != 404 {
		t.Fatalf("%d", r.Status)
	}
	if r := e.Call(t, c2, "POST", "/v1/invoices/"+i1.Str("uuid")+"/download-link", "", nil); r.Status != 404 {
		t.Fatalf("link to another customer's invoice: %d", r.Status)
	}
	if l := invItems(e.Call(t, c2, "GET", "/v1/invoices", "", nil)); len(l) != 1 || l[0].(map[string]any)["uuid"] != i2.Str("uuid") {
		t.Fatalf("%v", l)
	}
	// The shop sees both, newest first, and pages through them.
	all := e.Call(t, w.owner, "GET", "/v1/admin/invoices?limit=1", "", nil)
	if got := invItems(all); len(got) != 1 || got[0].(map[string]any)["uuid"] != i2.Str("uuid") || all.Str("next_cursor") == "" {
		t.Fatalf("%v", all.Body)
	}
	next := e.Call(t, w.owner, "GET", "/v1/admin/invoices?limit=1&cursor="+all.Str("next_cursor"), "", nil)
	if got := invItems(next); len(got) != 1 || got[0].(map[string]any)["uuid"] != i1.Str("uuid") || next.Str("next_cursor") != "" {
		t.Fatalf("%v", next.Body)
	}
	if r := e.Call(t, w.owner, "GET", "/v1/admin/invoices?limit=0", "", nil); r.Status != 400 {
		t.Fatalf("%d", r.Status)
	}
	if r := e.Call(t, w.owner, "GET", "/v1/admin/invoices?cursor=abc", "", nil); r.Status != 400 {
		t.Fatalf("%d", r.Status)
	}
	// A customer cannot reach the shop's routes.
	for _, p := range []string{"/v1/admin/invoices", "/v1/admin/invoice-settings"} {
		if r := e.Call(t, c1, "GET", p, "", nil); r.Status != 403 {
			t.Fatalf("%s: %d", p, r.Status)
		}
	}
}

func TestOnlyTheOwnerChangesTheInvoiceDetails(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	acct := e.Staff(t, e.A, "a@a.test", "accountant")
	counterStaff := e.Staff(t, e.A, "c@a.test", "counter_staff")
	body := map[string]any{"legal_name": "X", "gstin": "27ABCDE1234F1Z5", "state_code": "27", "address": "Y", "invoice_prefix": "ZZ"}
	if r := e.Call(t, acct, "PUT", "/v1/admin/invoice-settings", "", body); r.Status != 403 {
		t.Fatalf("accountant wrote: %d", r.Status)
	}
	if r := e.Call(t, acct, "GET", "/v1/admin/invoice-settings", "", nil); r.Status != 200 {
		t.Fatalf("accountant read: %d", r.Status)
	}
	if r := e.Call(t, counterStaff, "GET", "/v1/admin/invoice-settings", "", nil); r.Status != 403 {
		t.Fatalf("counter staff read: %d", r.Status)
	}
	for name, mutate := range map[string]map[string]any{
		"bad gstin":      {"gstin": "NOT-A-GSTIN"},
		"state mismatch": {"state_code": "29"},
		"long prefix":    {"invoice_prefix": "TOOLONG"},
		"no address":     {"address": ""},
	} {
		b := map[string]any{}
		for k, v := range body {
			b[k] = v
		}
		for k, v := range mutate {
			b[k] = v
		}
		if r := e.Call(t, w.owner, "PUT", "/v1/admin/invoice-settings", "", b); r.Status != 400 {
			t.Fatalf("%s: %d %v", name, r.Status, r.Body)
		}
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'invoice_profile.saved'`); n != 1 {
		t.Fatalf("%d audit rows", n)
	}
}

func TestCreditNoteForAReversedSale(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	cust := w.customer(t, e.A, "9876500601")
	txn := w.buy(t, cust, 103_000)
	inv := w.issue(t, cust, txn)
	path := "/v1/admin/invoices/" + inv.Str("uuid") + "/credit-note"

	// Nothing to cancel until the ledger reverses the sale.
	if r := e.Call(t, w.owner, "POST", path, "", nil); r.Status != 409 || r.ErrCode() != "not_reversed" {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	if e.Count(t, `SELECT count(*) FROM invoice_counters WHERE series = 'credit_note'`) != 0 {
		t.Fatal("a refused credit note took a number")
	}
	w.reverse(t, e.A, txn)
	cn := e.Call(t, w.owner, "POST", path, "", nil)
	if cn.Status != 201 || cn.Str("kind") != "credit_note" || cn.Str("original_number") != inv.Str("number") {
		t.Fatalf("%d %v", cn.Status, cn.Body)
	}
	fy := invoice.FiscalYear(e.Clock.Now())
	if cn.Str("number") != "SHAC/"+fy+"/000001" {
		t.Fatal(cn.Str("number"))
	}
	for _, k := range []string{"total_paise", "gross_paise", "quantity_mg"} {
		if cn.Int(k) != inv.Int(k) {
			t.Fatalf("%s: %d vs %d", k, cn.Int(k), inv.Int(k))
		}
	}
	// Same document again, and the invoice itself is untouched.
	if again := e.Call(t, w.owner, "POST", path, "", nil); again.Status != 200 || again.Str("uuid") != cn.Str("uuid") {
		t.Fatalf("%d %v", again.Status, again.Body)
	}
	if e.Count(t, `SELECT count(*) FROM invoices WHERE kind = 'credit_note'`) != 1 || e.Count(t, `SELECT count(*) FROM invoices WHERE kind = 'invoice'`) != 1 {
		t.Fatal("wrong document count")
	}
	if got := e.Count(t, `SELECT last_seq FROM invoice_counters WHERE series = 'credit_note'`); got != 1 {
		t.Fatalf("credit note counter %d", got)
	}
	// A credit note cannot be cancelled in turn, and a customer cannot issue one.
	if r := e.Call(t, w.owner, "POST", "/v1/admin/invoices/"+cn.Str("uuid")+"/credit-note", "", nil); r.Status != 404 {
		t.Fatalf("credit note of a credit note: %d", r.Status)
	}
	if r := e.Call(t, cust, "POST", path, "", nil); r.Status != 403 {
		t.Fatalf("customer issued a credit note: %d", r.Status)
	}
	// The customer sees both documents.
	if l := invItems(e.Call(t, cust, "GET", "/v1/invoices", "", nil)); len(l) != 2 {
		t.Fatalf("%v", l)
	}
	if got := e.Call(t, cust, "GET", "/v1/invoices/"+cn.Str("uuid"), "", nil); got.Str("original_number") != inv.Str("number") {
		t.Fatalf("%v", got.Body)
	}
}

func TestIssuedDocumentsCannotBeChanged(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	cust := w.customer(t, e.A, "9876500701")
	inv := w.issue(t, cust, w.buy(t, cust, 103_000))
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE invoices SET total_paise = 1 WHERE uuid = $1::uuid`, inv.Str("uuid")); err == nil {
		t.Fatal("an invoice was updated")
	}
	if _, err := e.DB.Admin.Exec(context.Background(), `DELETE FROM invoices`); err == nil {
		t.Fatal("an invoice was deleted")
	}
	if _, err := e.DB.Admin.Exec(context.Background(), `TRUNCATE invoices`); err == nil {
		t.Fatal("invoices were truncated")
	}
	err := e.DB.App.WithTenantTx(e.Ctx(e.A), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `UPDATE invoices SET buyer_name = 'x'`)
		return err
	})
	if err == nil {
		t.Fatal("the application role updated an invoice")
	}
	// The tax split must add up, whatever a bug tries to insert.
	_, err = e.DB.Admin.Exec(context.Background(), `INSERT INTO invoices (tenant_id, customer_id, transaction_id, transaction_uuid, kind, fiscal_year, seq, number,
		issued_at, supply_at, seller_legal_name, seller_gstin, seller_state_code, seller_address, buyer_name, metal, hsn_code, quantity_mg, rate_paise_g,
		gross_paise, total_paise, gst_bps, taxable_paise, cgst_paise, sgst_paise, original_invoice_id)
		SELECT tenant_id, customer_id, transaction_id, transaction_uuid, 'credit_note', fiscal_year, 99, 'X/1', issued_at, supply_at, seller_legal_name,
		seller_gstin, seller_state_code, seller_address, buyer_name, metal, hsn_code, quantity_mg, rate_paise_g, gross_paise, total_paise, gst_bps, 1, 1, 1, id FROM invoices`)
	if err == nil {
		t.Fatal("an invoice whose tax does not add up was accepted")
	}
}

func TestDownloadLinksExpire(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	cust := w.customer(t, e.A, "9876500801")
	inv := w.issue(t, cust, w.buy(t, cust, 103_000))
	path := "/v1/invoices/" + inv.Str("uuid") + "/download-link"

	link := e.Call(t, cust, "POST", path, "", nil)
	if link.Status != 200 || !strings.HasPrefix(link.Str("url"), "/v1/documents/") {
		t.Fatalf("%d %v", link.Status, link.Body)
	}
	exp, err := time.Parse(time.RFC3339, link.Str("expires_at"))
	if err != nil || !exp.Equal(e.Clock.Now().Add(invoice.DefaultLinkTTL)) {
		t.Fatalf("expires %v (%v), now %v", link.Str("expires_at"), err, e.Clock.Now())
	}
	// The link works without signing in and gives a PDF of that invoice.
	code, ctype, body := e.fetch(t, e.A, link.Str("url"))
	if code != 200 || ctype != "application/pdf" || !strings.HasPrefix(string(body), "%PDF-1.4") || !strings.Contains(string(body), inv.Str("number")) {
		t.Fatalf("%d %s %.60q", code, ctype, body)
	}
	// It stays good until the second it expires.
	e.Clock.Advance(invoice.DefaultLinkTTL - time.Second)
	if code, _, _ := e.fetch(t, e.A, link.Str("url")); code != 200 {
		t.Fatalf("before expiry: %d", code)
	}
	e.Clock.Advance(time.Second)
	if code, _, _ := e.fetch(t, e.A, link.Str("url")); code != 404 {
		t.Fatalf("after expiry: %d", code)
	}
	// A longer wish is allowed up to a day, a shorter one is raised to a minute, and a bad one is refused.
	long := e.Call(t, cust, "POST", path, "", map[string]any{"ttl_seconds": 7 * 24 * 3600})
	if exp, _ := time.Parse(time.RFC3339, long.Str("expires_at")); !exp.Equal(e.Clock.Now().Add(invoice.MaxLinkTTL)) {
		t.Fatalf("%v", long.Body)
	}
	short := e.Call(t, cust, "POST", path, "", map[string]any{"ttl_seconds": 1})
	if exp, _ := time.Parse(time.RFC3339, short.Str("expires_at")); !exp.Equal(e.Clock.Now().Add(invoice.MinLinkTTL)) {
		t.Fatalf("%v", short.Body)
	}
	if r := e.Call(t, cust, "POST", path, "", map[string]any{"ttl_seconds": -5}); r.Status != 400 {
		t.Fatalf("%d", r.Status)
	}
	// A tampered or invented token learns nothing: always the same plain 404.
	tok := strings.TrimPrefix(long.Str("url"), "/v1/documents/")
	for _, bad := range []string{tok[:len(tok)-3] + "AAA", "x" + tok, "garbage", strings.Replace(tok, ".", "", 1)} {
		if code, _, b := e.fetch(t, e.A, "/v1/documents/"+bad); code != 404 || strings.Contains(string(b), "expire") || strings.Contains(string(b), "signature") {
			t.Fatalf("%q: %d %s", bad, code, b)
		}
	}
	// The shop's own link works for the shop's document.
	adm := e.Call(t, w.owner, "POST", "/v1/admin/invoices/"+inv.Str("uuid")+"/download-link", "", nil)
	if code, _, _ := e.fetch(t, e.A, adm.Str("url")); adm.Status != 200 || code != 200 {
		t.Fatalf("%d %d", adm.Status, code)
	}
}

func TestMonthlyStatement(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	cust := e.Customer(t, e.A, "9876500901")
	other := e.Customer(t, e.A, "9876500902")
	staff := e.Staff(t, e.A, "s@a.test", "counter_staff")

	// Two purchases in September 2026 and one in October (India time).
	e.Clock.Set(time.Date(2026, 9, 10, 6, 30, 0, 0, time.UTC))
	e.Fund(t, staff, cust, "gold", 103_000)
	e.Fund(t, staff, other, "gold", 206_000)
	e.Clock.Set(time.Date(2026, 9, 20, 6, 30, 0, 0, time.UTC))
	e.Fund(t, staff, cust, "silver", 51_500)
	e.Clock.Set(time.Date(2026, 10, 5, 6, 30, 0, 0, time.UTC))
	e.Fund(t, staff, cust, "gold", 103_000)

	// September has not ended yet on 25 September, and a bad month is refused.
	e.Clock.Set(time.Date(2026, 9, 25, 6, 30, 0, 0, time.UTC))
	if r := e.Call(t, cust, "POST", "/v1/statements", "", map[string]any{"month": "2026-09"}); r.Status != 422 || r.ErrCode() != "month_not_ended" {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	for _, m := range []string{"2026-9", "nope", "2026-13", ""} {
		if r := e.Call(t, cust, "POST", "/v1/statements", "", map[string]any{"month": m}); r.Status != 400 {
			t.Fatalf("%q: %d", m, r.Status)
		}
	}
	if e.Count(t, `SELECT count(*) FROM statements`) != 0 {
		t.Fatal("a refused statement left a row")
	}
	// 30 September 20:00 UTC is already 1 October in India.
	e.Clock.Set(time.Date(2026, 9, 30, 20, 0, 0, 0, time.UTC))
	sep := e.Call(t, cust, "POST", "/v1/statements", "", map[string]any{"month": "2026-09"})
	if sep.Status != 201 || sep.Str("month") != "2026-09" || sep.Str("shop") != "Shop Jewellers" {
		t.Fatalf("%d %v", sep.Status, sep.Body)
	}
	gold, silver := sep.Body["gold"].(map[string]any), sep.Body["silver"].(map[string]any)
	if gold["opening_mg"].(float64) != 0 || gold["credit_mg"].(float64) <= 0 || gold["debit_mg"].(float64) != 0 || gold["closing_mg"] != gold["credit_mg"] {
		t.Fatalf("gold %v", gold)
	}
	if silver["closing_mg"].(float64) <= 0 {
		t.Fatalf("silver %v", silver)
	}
	lines := sep.Body["lines"].([]any)
	if len(lines) != 2 {
		t.Fatalf("%d lines (the October purchase and the other customer must be left out): %v", len(lines), lines)
	}
	if l := lines[0].(map[string]any); l["line_no"].(float64) != 1 || l["metal"] != "gold" || l["type"] != "buy_counter" || l["balance_mg"] != gold["closing_mg"] {
		t.Fatalf("%v", l)
	}

	// Asking again returns the same statement.
	again := e.Call(t, cust, "POST", "/v1/statements", "", map[string]any{"month": "2026-09"})
	if again.Status != 200 || again.Str("uuid") != sep.Str("uuid") || len(again.Body["lines"].([]any)) != 2 {
		t.Fatalf("%d %v", again.Status, again.Body)
	}
	if e.Count(t, `SELECT count(*) FROM statements`) != 1 || e.Count(t, `SELECT count(*) FROM statement_lines`) != 2 {
		t.Fatal("a repeat wrote rows")
	}

	// October opens with September's closing balance and closes with the ledger.
	e.Clock.Set(time.Date(2026, 11, 2, 6, 30, 0, 0, time.UTC))
	oct := e.Call(t, cust, "POST", "/v1/statements", "", map[string]any{"month": "2026-10"})
	og := oct.Body["gold"].(map[string]any)
	if oct.Status != 201 || og["opening_mg"] != gold["closing_mg"] || len(oct.Body["lines"].([]any)) != 1 {
		t.Fatalf("%d %v", oct.Status, oct.Body)
	}
	if int64(og["closing_mg"].(float64)) != e.BalanceMg(t, cust.UUID, "gold") {
		t.Fatalf("closing %v, ledger %d", og["closing_mg"], e.BalanceMg(t, cust.UUID, "gold"))
	}
	// A month before anything happened still has a statement, with no lines.
	aug := e.Call(t, cust, "POST", "/v1/statements", "", map[string]any{"month": "2026-08"})
	if aug.Status != 201 || aug.Body["lines"] != nil || aug.Body["gold"].(map[string]any)["closing_mg"].(float64) != 0 {
		t.Fatalf("%d %v", aug.Status, aug.Body)
	}

	// Reading: own list newest first, own statement, and never the other customer's.
	list := invItems(e.Call(t, cust, "GET", "/v1/statements", "", nil))
	if len(list) != 3 || list[0].(map[string]any)["month"] != "2026-10" || list[2].(map[string]any)["month"] != "2026-08" {
		t.Fatalf("%v", list)
	}
	if r := e.Call(t, cust, "GET", "/v1/statements/"+sep.Str("uuid"), "", nil); r.Status != 200 || len(r.Body["lines"].([]any)) != 2 {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	if r := e.Call(t, other, "GET", "/v1/statements/"+sep.Str("uuid"), "", nil); r.Status != 404 {
		t.Fatalf("%d", r.Status)
	}
	if r := e.Call(t, other, "POST", "/v1/statements/"+sep.Str("uuid")+"/download-link", "", nil); r.Status != 404 {
		t.Fatalf("%d", r.Status)
	}
	if r := e.CallTenant(t, e.B, e.Customer(t, e.B, "9876500902").Token, "GET", "/v1/statements/"+sep.Str("uuid"), "", nil); r.Status != 404 {
		t.Fatalf("%d", r.Status)
	}

	// A link to the statement gives a PDF, and the stored statement cannot be changed.
	link := e.Call(t, cust, "POST", "/v1/statements/"+sep.Str("uuid")+"/download-link", "", nil)
	code, ctype, body := e.fetch(t, e.A, link.Str("url"))
	if link.Status != 200 || code != 200 || ctype != "application/pdf" || !strings.Contains(string(body), "ACCOUNT STATEMENT 2026-09") {
		t.Fatalf("%d %d %s", link.Status, code, ctype)
	}
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE statements SET gold_closing_mg = 0`); err == nil {
		t.Fatal("a statement was updated")
	}
	if _, err := e.DB.Admin.Exec(context.Background(), `DELETE FROM statement_lines`); err == nil {
		t.Fatal("statement lines were deleted")
	}
}

func TestStatementShowsAReversalInTheMonthItHappened(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	cust := e.Customer(t, e.A, "9876501001")
	e.Clock.Set(time.Date(2026, 9, 10, 6, 30, 0, 0, time.UTC))
	txn := w.buy(t, cust, 103_000)
	e.Clock.Set(time.Date(2026, 10, 10, 6, 30, 0, 0, time.UTC))
	w.reverse(t, e.A, txn)
	e.Clock.Set(time.Date(2026, 11, 2, 6, 30, 0, 0, time.UTC))

	sep := e.Call(t, cust, "POST", "/v1/statements", "", map[string]any{"month": "2026-09"})
	oct := e.Call(t, cust, "POST", "/v1/statements", "", map[string]any{"month": "2026-10"})
	sepGold, g := sep.Body["gold"].(map[string]any), oct.Body["gold"].(map[string]any)
	if sepGold["closing_mg"].(float64) <= 0 || g["debit_mg"].(float64) >= 0 || g["closing_mg"].(float64) != 0 || g["opening_mg"] != sepGold["closing_mg"] {
		t.Fatalf("sep %v\noct %v", sepGold, g)
	}
	// September was issued before the reversal and stays as issued.
	if got := e.Call(t, cust, "GET", "/v1/statements/"+sep.Str("uuid"), "", nil); got.Body["gold"].(map[string]any)["closing_mg"].(float64) <= 0 {
		t.Fatalf("%v", got.Body)
	}
}

func TestInvoiceRoutesAreOffWithoutTheService(t *testing.T) {
	e := New(t)
	app, err := serverWithout(e) // builds the server with sign in and prices only
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/v1/invoices", nil)
	req.Host = e.A.Domain
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 404 {
		t.Fatalf("%d", resp.StatusCode)
	}
}

func TestLinksAreRefusedWithoutAKey(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	cust := w.customer(t, e.A, "9876501101")
	inv := w.issue(t, cust, w.buy(t, cust, 51_500))
	e.Invoice.Signer = invoice.Signer{}
	if r := e.Call(t, cust, "POST", "/v1/invoices/"+inv.Str("uuid")+"/download-link", "", nil); r.Status != 503 {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	if code, _, _ := e.fetch(t, e.A, "/v1/documents/x.y"); code != 503 {
		t.Fatalf("%d", code)
	}
}

func TestInvoiceListPagesWithOpaqueCursorAndTies(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	// The test clock does not move, so every invoice below is issued at the same instant: the order within a tie must still
	// be stable, and paging must neither skip nor repeat a document.
	var want []string
	for i := 0; i < 5; i++ {
		c := w.customer(t, e.A, fmt.Sprintf("98765011%02d", i))
		want = append(want, w.issue(t, c, w.buy(t, c, 51_500)).Str("uuid"))
	}
	if n := e.Count(t, `SELECT count(DISTINCT issued_at) FROM invoices`); n != 1 {
		t.Fatalf("%d distinct issue times, the test wants a tie", n)
	}
	seen := map[string]bool{}
	var order []string
	cursor := ""
	for page := 0; page < 10; page++ {
		path := "/v1/admin/invoices?limit=2"
		if cursor != "" {
			path += "&cursor=" + cursor
		}
		r := e.Call(t, w.owner, "GET", path, "", nil)
		if r.Status != 200 {
			t.Fatalf("%d %v", r.Status, r.Body)
		}
		for _, it := range invItems(r) {
			id := it.(map[string]any)["uuid"].(string)
			if seen[id] {
				t.Fatalf("%s came twice", id)
			}
			seen[id] = true
			order = append(order, id)
		}
		cursor = r.Str("next_cursor")
		if cursor == "" {
			break
		}
		// The cursor is opaque: it is not a number and holds no internal id.
		if _, err := strconv.Atoi(cursor); err == nil {
			t.Fatalf("cursor %s is a number", cursor)
		}
		if page == 0 && len(invItems(r)) != 2 {
			t.Fatalf("first page has %d", len(invItems(r)))
		}
	}
	if len(order) != 5 {
		t.Fatalf("paged through %d of 5: %v", len(order), order)
	}
	for _, id := range want {
		if !seen[id] {
			t.Fatalf("%s was skipped", id)
		}
	}
	// Newest first inside a tie: uuids come in descending order.
	for i := 1; i < len(order); i++ {
		if order[i-1] < order[i] {
			t.Fatalf("not descending: %v", order)
		}
	}
	// A cursor that was changed, or an old style number, is refused.
	good := e.Call(t, w.owner, "GET", "/v1/admin/invoices?limit=1", "", nil).Str("next_cursor")
	for _, bad := range []string{"5", "abc", good + "x", good[:len(good)-3], "MTIzfG5vdC1hLXV1aWQ"} {
		if r := e.Call(t, w.owner, "GET", "/v1/admin/invoices?cursor="+bad, "", nil); r.Status != 400 {
			t.Fatalf("cursor %q: %d", bad, r.Status)
		}
	}
	// A cursor of one shop does not open another shop's list: it only marks a position, the rows still come from the tenant.
	ownerB := e.Staff(t, e.B, "o@b.test", "owner")
	if r := e.CallTenant(t, e.B, ownerB.Token, "GET", "/v1/admin/invoices?cursor="+good, "", nil); r.Status != 200 || len(invItems(r)) != 0 {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
}

func TestInvoiceListNamesTheInvoiceACreditNoteCancels(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	cust := w.customer(t, e.A, "9876501201")
	txn := w.buy(t, cust, 103_000)
	inv := w.issue(t, cust, txn)
	w.reverse(t, e.A, txn)
	if cn := e.Call(t, w.owner, "POST", "/v1/admin/invoices/"+inv.Str("uuid")+"/credit-note", "", nil); cn.Status != 201 {
		t.Fatalf("%d", cn.Status)
	}
	for _, path := range []string{"/v1/invoices", "/v1/admin/invoices"} {
		tok := cust
		if strings.Contains(path, "admin") {
			tok = w.owner
		}
		found := false
		for _, it := range invItems(e.Call(t, tok, "GET", path, "", nil)) {
			m := it.(map[string]any)
			if m["kind"] == "credit_note" {
				found = true
				if m["original_number"] != inv.Str("number") {
					t.Fatalf("%s: %v", path, m)
				}
			} else if _, has := m["original_number"]; has {
				t.Fatalf("%s: an invoice names an original: %v", path, m)
			}
		}
		if !found {
			t.Fatalf("%s: no credit note listed", path)
		}
	}
}

func TestStatementForAnUnknownCustomerIsNotFound(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	e.Clock.Set(time.Date(2026, 11, 2, 6, 30, 0, 0, time.UTC))
	_, err := e.Invoice.IssueStatement(e.Ctx(e.A), invoice.Actor{CustomerID: 987654321}, "2026-09")
	if !errors.Is(err, invoice.ErrNotFound) {
		t.Fatalf("%v", err)
	}
	if e.Count(t, `SELECT count(*) FROM statements`) != 0 {
		t.Fatal("a statement was written")
	}
}
