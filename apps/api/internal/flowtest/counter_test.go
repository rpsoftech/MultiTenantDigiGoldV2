package flowtest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

func credit(customer Session, metal string, amount, discount int64) map[string]any {
	return map[string]any{"customer_uuid": customer.UUID, "metal": metal, "amount_paise": amount, "discount_paise": discount}
}

func TestCounterCreditHappyPath(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "counter_staff")
	cust := e.Customer(t, e.A, "9876500001")

	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	if cr.Status != 201 || cr.Str("status") != "pending" {
		t.Fatalf("create: %d %v", cr.Status, cr.Body)
	}
	if _, leaked := cr.Body["otp"]; leaked {
		t.Fatal("code must never be in the staff response")
	}
	// Rs 6,000 at Rs 6,000 a gram is exactly one gram.
	if cr.Int("quantity_mg") != 1000 || cr.Int("rate_paise_g") != RatePaiseG || cr.Int("payable_paise") != 600_000 {
		t.Fatalf("priced wrong: %v", cr.Body)
	}
	if n := e.BalanceMg(t, cust.UUID, "gold"); n != 0 {
		t.Fatalf("balance before confirm = %d", n)
	}
	code, ok := e.Notify.LastCode()
	if !ok || code.Phone != "9876500001" || code.Purpose != "counter_credit" || len(code.OTP) != 6 {
		t.Fatalf("code: %+v %v", code, ok)
	}

	cf := e.Call(t, staff, "POST", "/v1/counter/credits/"+cr.Str("uuid")+"/confirm", "", map[string]any{"otp": code.OTP})
	if cf.Status != 200 || cf.Str("status") != "confirmed" || cf.Str("transaction_uuid") == "" {
		t.Fatalf("confirm: %d %v", cf.Status, cf.Body)
	}
	rc, _ := cf.Body["receipt"].(map[string]any)
	if rc == nil || rc["reference"] != cf.Str("transaction_uuid") || rc["quantity_mg"] != float64(1000) {
		t.Fatalf("receipt: %v", cf.Body["receipt"])
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 1000 {
		t.Fatalf("balance = %d", got)
	}
	if e.Notify.ReceiptCount() != 1 {
		t.Fatalf("receipts sent = %d", e.Notify.ReceiptCount())
	}

	var typ, mode, status, ip, note string
	var paid, qty, rate, disc int64
	var staffSet bool
	if err := e.DB.Admin.QueryRow(context.Background(),
		`SELECT type::text, payment_mode::text, status::text, host(ip), amount_paise, quantity_mg, rate_paise_g, discount_paise,
		        created_by_staff IS NOT NULL, note FROM transactions WHERE uuid = $1::uuid`, cf.Str("transaction_uuid")).
		Scan(&typ, &mode, &status, &ip, &paid, &qty, &rate, &disc, &staffSet, &note); err != nil {
		t.Fatal(err)
	}
	if typ != "buy_counter" || mode != "counter" || status != "completed" || ip == "" || paid != 600_000 || qty != 1000 ||
		rate != RatePaiseG || disc != 0 || !staffSet || note == "" {
		t.Fatalf("transaction row: %s %s %s %s %d %d %d %d %v %q", typ, mode, status, ip, paid, qty, rate, disc, staffSet, note)
	}
	if e.Count(t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND action IN ('counter_credit_requested','counter_credit_confirmed')`, e.A.ID) != 2 {
		t.Fatal("audit rows missing")
	}
	// The code itself is never stored or logged in audit detail.
	if e.Count(t, `SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%' || $1 || '%'`, code.OTP) != 0 {
		t.Fatal("code leaked into audit")
	}
	g := e.Call(t, staff, "GET", "/v1/counter/credits/"+cr.Str("uuid"), "", nil)
	if g.Status != 200 || g.Str("status") != "confirmed" || g.Body["receipt"] == nil {
		t.Fatalf("get: %d %v", g.Status, g.Body)
	}
}

func TestCounterDiscount(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500002")

	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 50_000))
	if cr.Status != 201 || cr.Int("payable_paise") != 550_000 || cr.Int("discount_paise") != 50_000 || cr.Int("quantity_mg") != 1000 {
		t.Fatalf("discount create: %d %v", cr.Status, cr.Body)
	}
	code, _ := e.Notify.LastCode()
	cf := e.Call(t, staff, "POST", "/v1/counter/credits/"+cr.Str("uuid")+"/confirm", "", map[string]any{"otp": code.OTP})
	if cf.Status != 200 {
		t.Fatalf("confirm: %v", cf.Body)
	}
	var paid, disc, entryValue int64
	if err := e.DB.Admin.QueryRow(context.Background(),
		`SELECT t.amount_paise, t.discount_paise, l.amount_paise FROM transactions t JOIN ledger_entries l ON l.transaction_id = t.id
		 WHERE t.uuid = $1::uuid`, cf.Str("transaction_uuid")).Scan(&paid, &disc, &entryValue); err != nil {
		t.Fatal(err)
	}
	// The customer pays 5,500; the metal is still worth 6,000 on the ledger.
	if paid != 550_000 || disc != 50_000 || entryValue != 600_000 {
		t.Fatalf("paid=%d discount=%d entry value=%d", paid, disc, entryValue)
	}
}

func TestCounterRejectsBadDiscountAndInput(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500003")
	for name, body := range map[string]map[string]any{
		"discount equals amount": credit(cust, "gold", 100_000, 100_000),
		"discount above amount":  credit(cust, "gold", 100_000, 100_001),
		"negative discount":      credit(cust, "gold", 100_000, -1),
		"zero amount":            credit(cust, "gold", 0, 0),
		"negative amount":        credit(cust, "gold", -5, 0),
		"unknown metal":          credit(cust, "platinum", 100_000, 0),
		"bad customer":           {"customer_uuid": "nope", "metal": "gold", "amount_paise": 100_000},
	} {
		if r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("bad"), body); r.Status != 400 {
			t.Errorf("%s: status %d %v", name, r.Status, r.Body)
		}
	}
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", "", credit(cust, "gold", 100_000, 0)); r.Status != 400 || r.ErrCode() != "idempotency_key_required" {
		t.Errorf("no key: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", "short", credit(cust, "gold", 100_000, 0)); r.Status != 400 {
		t.Errorf("short key: %d", r.Status)
	}
	unknown := credit(cust, "gold", 100_000, 0)
	unknown["customer_uuid"] = "00000000-0000-4000-8000-000000000000"
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("u"), unknown); r.Status != 404 || r.ErrCode() != "customer_not_found" {
		t.Errorf("unknown customer: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM counter_credit_requests`); n != 0 {
		t.Fatalf("%d requests stored by bad calls", n)
	}
}

func TestCounterServerDecidesThePrice(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500004")
	body := credit(cust, "gold", 300_000, 0)
	// A client that tries to dictate quantity or rate is ignored: the server prices from the rate it holds.
	body["quantity_mg"] = 999_999
	body["rate_paise_g"] = 1
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), body)
	if cr.Status != 201 || cr.Int("quantity_mg") != 500 || cr.Int("rate_paise_g") != RatePaiseG {
		t.Fatalf("%d %v", cr.Status, cr.Body)
	}
	// Margin and GST come from the tenant's settings.
	if _, err := e.DB.Admin.Exec(context.Background(),
		`UPDATE pricing_settings SET margin_type = 'fixed_amount', margin_value = 20000, gst_enabled = true, gst_bps = 300
		 WHERE tenant_id = $1 AND metal = 'gold'`, e.A.ID); err != nil {
		t.Fatal(err)
	}
	cr2 := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), body)
	// (600000 + 20000) * 1.03 = 638600 a gram; 300000 buys 469 mg.
	if cr2.Status != 201 || cr2.Int("rate_paise_g") != 638_600 || cr2.Int("quantity_mg") != 469 {
		t.Fatalf("%d %v", cr2.Status, cr2.Body)
	}
}

func TestCounterPricingFailuresPassThrough(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500005")
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE customers SET kyc_tier = 'none' WHERE uuid = $1::uuid`, cust.UUID); err != nil {
		t.Fatal(err)
	}
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 6_000_000, 0)); r.Status != 422 || r.ErrCode() != "kyc_required" {
		t.Errorf("over no-kyc limit: %d %v", r.Status, r.Body)
	}
	e.Rates.SetAbsent(true)
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 100_000, 0)); r.Status != 503 {
		t.Errorf("rates down: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM counter_credit_requests`); n != 0 {
		t.Fatalf("%d requests stored", n)
	}
	if e.Notify.CodeCount(notify.PurposeCounterCredit) != 0 {
		t.Fatal("a code was sent for a request that was never made")
	}
}

func TestCounterCreateIsIdempotent(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500006")
	key := Key("same")
	first := e.Call(t, staff, "POST", "/v1/counter/credits", key, credit(cust, "gold", 600_000, 0))
	again := e.Call(t, staff, "POST", "/v1/counter/credits", key, credit(cust, "gold", 600_000, 0))
	if first.Status != 201 || again.Status != 200 || first.Str("uuid") != again.Str("uuid") {
		t.Fatalf("first %d %v / again %d %v", first.Status, first.Body, again.Status, again.Body)
	}
	if e.Notify.CodeCount(notify.PurposeCounterCredit) != 1 {
		t.Fatalf("%d codes sent for one request", e.Notify.CodeCount(notify.PurposeCounterCredit))
	}
	if n := e.Count(t, `SELECT count(*) FROM counter_credit_requests`); n != 1 {
		t.Fatalf("%d requests", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM rate_quotes`); n != 1 {
		t.Fatalf("%d quotes: a retry must not lock a new price", n)
	}
	for name, body := range map[string]map[string]any{
		"other amount":   credit(cust, "gold", 700_000, 0),
		"other discount": credit(cust, "gold", 600_000, 10),
		"other metal":    credit(cust, "silver", 600_000, 0),
	} {
		if r := e.Call(t, staff, "POST", "/v1/counter/credits", key, body); r.Status != 409 || r.ErrCode() != "idempotency_key_reused" {
			t.Errorf("%s: %d %v", name, r.Status, r.Body)
		}
	}
}

func TestCounterCreateConcurrentSameKey(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500007")
	key := Key("race")
	const n = 8
	var wg sync.WaitGroup
	uuids := make([]string, n)
	statuses := make([]int, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := e.Call(t, staff, "POST", "/v1/counter/credits", key, credit(cust, "gold", 600_000, 0))
			uuids[i], statuses[i] = r.Str("uuid"), r.Status
		}()
	}
	wg.Wait()
	for i := range uuids {
		if statuses[i] != 200 && statuses[i] != 201 || uuids[i] != uuids[0] {
			t.Fatalf("call %d: %d %s (first %s)", i, statuses[i], uuids[i], uuids[0])
		}
	}
	if c := e.Count(t, `SELECT count(*) FROM counter_credit_requests`); c != 1 {
		t.Fatalf("%d requests", c)
	}
}

func TestCounterConfirmIsIdempotentAndWritesOnce(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500008")
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	code, _ := e.Notify.LastCode()
	path := "/v1/counter/credits/" + cr.Str("uuid") + "/confirm"
	first := e.Call(t, staff, "POST", path, "", map[string]any{"otp": code.OTP})
	again := e.Call(t, staff, "POST", path, "", map[string]any{"otp": code.OTP})
	if first.Status != 200 || again.Status != 200 || first.Str("transaction_uuid") != again.Str("transaction_uuid") {
		t.Fatalf("%d %v / %d %v", first.Status, first.Body, again.Status, again.Body)
	}
	if again.Int("balance_mg") != 1000 {
		t.Fatalf("replay balance %v", again.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM ledger_entries`); n != 1 {
		t.Fatalf("%d ledger entries", n)
	}
	if e.Notify.ReceiptCount() != 1 {
		t.Fatalf("%d receipts for one credit", e.Notify.ReceiptCount())
	}
	// A confirmed request does not open to a wrong code either.
	if r := e.Call(t, staff, "POST", path, "", map[string]any{"otp": "000000"}); r.Status != 422 {
		t.Fatalf("wrong code on confirmed: %d", r.Status)
	}
	if n := e.Count(t, `SELECT count(*) FROM ledger_entries`); n != 1 {
		t.Fatalf("%d ledger entries", n)
	}
}

func TestCounterConfirmConcurrentWritesOnce(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500009")
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	code, _ := e.Notify.LastCode()
	path := "/v1/counter/credits/" + cr.Str("uuid") + "/confirm"
	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r := e.Call(t, staff, "POST", path, "", map[string]any{"otp": code.OTP}); r.Status != 200 {
				t.Errorf("confirm: %d %v", r.Status, r.Body)
			}
		}()
	}
	wg.Wait()
	if n := e.Count(t, `SELECT count(*) FROM ledger_entries`); n != 1 {
		t.Fatalf("%d ledger entries", n)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 1000 {
		t.Fatalf("balance %d", got)
	}
}

func TestCounterWrongAndLockedCode(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500010")
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	good, _ := e.Notify.LastCode()
	bad := "000000"
	if good.OTP == bad {
		bad = "111111"
	}
	path := "/v1/counter/credits/" + cr.Str("uuid") + "/confirm"
	for i := 0; i < 4; i++ {
		if r := e.Call(t, staff, "POST", path, "", map[string]any{"otp": bad}); r.Status != 422 || r.ErrCode() != "invalid_otp" {
			t.Fatalf("attempt %d: %d %v", i, r.Status, r.Body)
		}
	}
	if n := e.Count(t, `SELECT count(*) FROM ledger_entries`); n != 0 {
		t.Fatal("ledger written after wrong codes")
	}
	// The fifth wrong code is the lockout: 429 on that call, and on every call after it, even with the right code.
	if r := e.Call(t, staff, "POST", path, "", map[string]any{"otp": bad}); r.Status != 429 || r.ErrCode() != "otp_locked" {
		t.Fatalf("locking attempt: %d %v", r.Status, r.Body)
	}
	for _, otp := range []string{good.OTP, bad} {
		if r := e.Call(t, staff, "POST", path, "", map[string]any{"otp": otp}); r.Status != 429 || r.ErrCode() != "otp_locked" {
			t.Fatalf("after lockout: %d %v", r.Status, r.Body)
		}
	}
	if g := e.Call(t, staff, "GET", "/v1/counter/credits/"+cr.Str("uuid"), "", nil); g.Str("status") != "cancelled" {
		t.Fatalf("status %v", g.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM ledger_entries`); n != 0 {
		t.Fatal("ledger written")
	}
}

func TestCounterRightCodeAfterFewWrongStillWorks(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500011")
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	good, _ := e.Notify.LastCode()
	bad := "000000"
	if good.OTP == bad {
		bad = "111111"
	}
	path := "/v1/counter/credits/" + cr.Str("uuid") + "/confirm"
	e.Call(t, staff, "POST", path, "", map[string]any{"otp": bad})
	e.Call(t, staff, "POST", path, "", map[string]any{"otp": bad})
	if r := e.Call(t, staff, "POST", path, "", map[string]any{"otp": good.OTP}); r.Status != 200 {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
}

func TestCounterExpiredCode(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500012")
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	code, _ := e.Notify.LastCode()
	// The code never outlives the rate lock, which is 2 to 3 minutes.
	exp, err := time.Parse(time.RFC3339Nano, cr.Str("expires_at"))
	if err != nil || exp.Sub(e.Clock.Now()) > 3*time.Minute {
		t.Fatalf("expires_at %q (%v)", cr.Str("expires_at"), err)
	}
	e.Clock.Advance(3*time.Minute + time.Second)
	path := "/v1/counter/credits/" + cr.Str("uuid") + "/confirm"
	if r := e.Call(t, staff, "POST", path, "", map[string]any{"otp": code.OTP}); r.Status != 410 || r.ErrCode() != "otp_expired" {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	if g := e.Call(t, staff, "GET", "/v1/counter/credits/"+cr.Str("uuid"), "", nil); g.Str("status") != "expired" {
		t.Fatalf("status %v", g.Body)
	}
	if r := e.Call(t, staff, "POST", path, "", map[string]any{"otp": code.OTP}); r.Status != 409 {
		t.Fatalf("second try: %d", r.Status)
	}
	if n := e.Count(t, `SELECT count(*) FROM ledger_entries`); n != 0 {
		t.Fatal("ledger written for an expired code")
	}
}

func TestCounterCancel(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500013")
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	code, _ := e.Notify.LastCode()
	base := "/v1/counter/credits/" + cr.Str("uuid")
	for i := 0; i < 2; i++ { // cancelling twice is fine
		if r := e.Call(t, staff, "POST", base+"/cancel", "", nil); r.Status != 200 || r.Str("status") != "cancelled" {
			t.Fatalf("cancel %d: %d %v", i, r.Status, r.Body)
		}
	}
	if r := e.Call(t, staff, "POST", base+"/confirm", "", map[string]any{"otp": code.OTP}); r.Status != 409 {
		t.Fatalf("confirm after cancel: %d", r.Status)
	}
	// A confirmed request cannot be cancelled.
	cr2 := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	code2, _ := e.Notify.LastCode()
	e.Call(t, staff, "POST", "/v1/counter/credits/"+cr2.Str("uuid")+"/confirm", "", map[string]any{"otp": code2.OTP})
	if r := e.Call(t, staff, "POST", "/v1/counter/credits/"+cr2.Str("uuid")+"/cancel", "", nil); r.Status != 409 {
		t.Fatalf("cancel confirmed: %d", r.Status)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 1000 {
		t.Fatalf("balance %d", got)
	}
}

func TestCounterCodeSendFailureCancelsRequest(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500014")
	e.Notify.FailOTP = errors.New("provider down")
	r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	// Delivery is asynchronous now: the request is accepted, and the consumer cancels it once the retries are used up.
	if r.Status != 201 {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	e.Events.Settle(t)
	if n := e.Count(t, `SELECT count(*) FROM events WHERE failed_at IS NOT NULL AND event_type = 'otp.counter_credit'`); n != 1 {
		t.Fatalf("%d failed delivery events", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM counter_credit_requests WHERE status = 'cancelled'`); n != 1 {
		t.Fatalf("%d cancelled requests", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM ledger_entries`); n != 0 {
		t.Fatal("ledger written")
	}
}

func TestCounterReceiptFailureDoesNotUndoCredit(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500015")
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	code, _ := e.Notify.LastCode()
	e.Notify.FailReceipt = errors.New("provider down")
	if r := e.Call(t, staff, "POST", "/v1/counter/credits/"+cr.Str("uuid")+"/confirm", "", map[string]any{"otp": code.OTP}); r.Status != 200 {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 1000 {
		t.Fatalf("balance %d", got)
	}
}

func TestCounterRoles(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "o@a.test", "owner")
	acct := e.Staff(t, e.A, "acc@a.test", "accountant")
	cust := e.Customer(t, e.A, "9876500016")
	body := credit(cust, "gold", 600_000, 0)
	if r := e.Call(t, acct, "POST", "/v1/counter/credits", Key("k"), body); r.Status != 403 {
		t.Errorf("accountant: %d", r.Status)
	}
	if r := e.Call(t, cust, "POST", "/v1/counter/credits", Key("k"), body); r.Status != 403 {
		t.Errorf("customer: %d", r.Status)
	}
	if r := e.CallTenant(t, e.A, "", "POST", "/v1/counter/credits", Key("k"), body); r.Status != 401 {
		t.Errorf("anonymous: %d", r.Status)
	}
	cr := e.Call(t, owner, "POST", "/v1/counter/credits", Key("k"), body)
	code, _ := e.Notify.LastCode()
	path := "/v1/counter/credits/" + cr.Str("uuid")
	for _, s := range []Session{acct, cust} {
		if r := e.Call(t, s, "POST", path+"/confirm", "", map[string]any{"otp": code.OTP}); r.Status != 403 {
			t.Errorf("confirm by non-staff: %d", r.Status)
		}
		if r := e.Call(t, s, "GET", path, "", nil); r.Status != 403 {
			t.Errorf("get by non-staff: %d", r.Status)
		}
	}
	if n := e.Count(t, `SELECT count(*) FROM ledger_entries`); n != 0 {
		t.Fatal("ledger written")
	}
}

func TestCounterTenantIsolation(t *testing.T) {
	e := New(t)
	sa := e.Staff(t, e.A, "s@a.test", "owner")
	sb := e.Staff(t, e.B, "s@b.test", "owner")
	ca := e.Customer(t, e.A, "9876500017")
	cb := e.Customer(t, e.B, "9876500017") // same phone, other tenant: another customer

	if ca.UUID == cb.UUID {
		t.Fatal("customers must be separate per tenant")
	}
	cr := e.Call(t, sa, "POST", "/v1/counter/credits", Key("k"), credit(ca, "gold", 600_000, 0))
	code, _ := e.Notify.LastCode()
	path := "/v1/counter/credits/" + cr.Str("uuid")

	// Tenant B staff cannot see, confirm or cancel it, nor credit tenant A's customer.
	if r := e.Call(t, sb, "GET", path, "", nil); r.Status != 404 {
		t.Errorf("read across tenants: %d", r.Status)
	}
	if r := e.Call(t, sb, "POST", path+"/confirm", "", map[string]any{"otp": code.OTP}); r.Status != 404 {
		t.Errorf("confirm across tenants: %d", r.Status)
	}
	if r := e.Call(t, sb, "POST", path+"/cancel", "", nil); r.Status != 404 {
		t.Errorf("cancel across tenants: %d", r.Status)
	}
	if r := e.Call(t, sb, "POST", "/v1/counter/credits", Key("k"), credit(ca, "gold", 600_000, 0)); r.Status != 404 {
		t.Errorf("credit foreign customer: %d", r.Status)
	}
	// A tenant A token does not work on tenant B's host.
	if r := e.CallTenant(t, e.B, sa.Token, "GET", path, "", nil); r.Status != 401 {
		t.Errorf("token across tenants: %d", r.Status)
	}
	if n := e.Count(t, `SELECT count(*) FROM ledger_entries`); n != 0 {
		t.Fatal("ledger written")
	}
	// The same idempotency key in two tenants names two different requests.
	key := Key("shared")
	r1 := e.Call(t, sa, "POST", "/v1/counter/credits", key, credit(ca, "gold", 600_000, 0))
	r2 := e.Call(t, sb, "POST", "/v1/counter/credits", key, credit(cb, "gold", 600_000, 0))
	if r1.Status != 201 || r2.Status != 201 || r1.Str("uuid") == r2.Str("uuid") {
		t.Fatalf("%d %d", r1.Status, r2.Status)
	}
	// Rows are tenant scoped in the database too.
	var n int
	if err := e.DB.App.WithTenantTx(e.Ctx(e.B), func(ctx context.Context, tx pgxTx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM counter_credit_requests WHERE tenant_id = $1`, e.A.ID).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("tenant B sees %d of A's requests (%v)", n, err)
	}
}

func TestRoutesAreAbsentWithoutTheirServices(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	app, err := serverWithout(e)
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"/v1/counter/credits", "/v1/withdrawals"} {
		req := newReq("POST", e.A.Domain, p, staff.Token)
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
		if err != nil || resp.StatusCode != 404 {
			t.Errorf("%s: %v %d", p, err, resp.StatusCode)
		}
	}
}
