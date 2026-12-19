package flowtest

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
)

func wd(metal string, qty int64, payout string) map[string]any {
	return map[string]any{"metal": metal, "quantity_mg": qty, "payout_type": payout}
}

// fundedWorld returns a tenant A with a counter staff, an owner and a customer holding 10 g of gold.
func fundedWorld(t *testing.T, phone string) (*Env, Session, Session) {
	t.Helper()
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "counter_staff")
	cust := e.Customer(t, e.A, phone)
	if q := e.Fund(t, staff, cust, "gold", 6_000_000); q != 10_000 {
		t.Fatalf("funded %d mg", q)
	}
	return e, staff, cust
}

func TestWithdrawalHappyPath(t *testing.T) {
	e, staff, cust := fundedWorld(t, "9876510001")
	before := e.Count(t, `SELECT count(*) FROM ledger_entries`)

	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 4000, "cash"))
	if cr.Status != 201 || cr.Str("status") != "requested" || len(cr.Str("otp")) != 6 {
		t.Fatalf("create: %d %v", cr.Status, cr.Body)
	}
	sent, _ := e.Notify.LastCode()
	if sent.Purpose != "withdrawal" || sent.OTP != cr.Str("otp") || sent.Phone != "9876510001" {
		t.Fatalf("code sent: %+v", sent)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 10_000 {
		t.Fatalf("request alone must not debit: %d", got)
	}
	base := "/v1/withdrawals/" + cr.Str("uuid")

	// The code is stored as a hash only.
	if e.Count(t, `SELECT count(*) FROM withdrawal_requests WHERE otp_hash = $1`, cr.Str("otp")) != 0 {
		t.Fatal("plaintext code stored")
	}
	ac := e.Call(t, staff, "POST", base+"/accept", "", nil)
	if ac.Status != 200 || ac.Str("status") != "accepted" {
		t.Fatalf("accept: %d %v", ac.Status, ac.Body)
	}
	if again := e.Call(t, staff, "POST", base+"/accept", "", nil); again.Status != 200 || again.Str("status") != "accepted" {
		t.Fatalf("accept twice: %d %v", again.Status, again.Body)
	}
	e.Clock.Advance(time.Minute)
	co := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp"), "note": "10 g coin"})
	if co.Status != 200 || co.Str("status") != "completed" || co.Int("balance_mg") != 6000 {
		t.Fatalf("complete: %d %v", co.Status, co.Body)
	}
	// 4 g at Rs 6,000 a gram.
	if co.Int("value_paise") != 2_400_000 || co.Int("rate_paise_g") != RatePaiseG {
		t.Fatalf("valued wrong: %v", co.Body)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 6000 {
		t.Fatalf("balance %d", got)
	}
	if n := e.Count(t, `SELECT count(*) FROM ledger_entries`); n != before+1 {
		t.Fatalf("ledger rows %d, want %d", n, before+1)
	}

	var typ, note, key string
	var qty, paid, entryQty, entryValue int64
	var completed time.Time
	if err := e.DB.Admin.QueryRow(context.Background(),
		`SELECT t.type::text, t.note, t.idempotency_key, t.quantity_mg, t.amount_paise, t.completed_at, l.quantity_mg, l.amount_paise
		 FROM transactions t JOIN ledger_entries l ON l.transaction_id = t.id WHERE t.uuid = $1::uuid`, co.Str("transaction_uuid")).
		Scan(&typ, &note, &key, &qty, &paid, &completed, &entryQty, &entryValue); err != nil {
		t.Fatal(err)
	}
	if typ != "withdrawal" || qty != -4000 || entryQty != -4000 || paid != 2_400_000 || entryValue != -2_400_000 || key == "" {
		t.Fatalf("rows: %s %d %d %d %d %q", typ, qty, entryQty, paid, entryValue, key)
	}
	// Timestamped note: names the payout and carries the time of the debit.
	if !strings.Contains(note, "cash") || !strings.Contains(note, completed.UTC().Format(time.RFC3339)) || !strings.Contains(note, "10 g coin") {
		t.Fatalf("note %q (debited at %s)", note, completed.UTC().Format(time.RFC3339))
	}
	if e.Notify.ReceiptCount() != 2 { // the funding receipt and this one
		t.Fatalf("receipts %d", e.Notify.ReceiptCount())
	}
	r := e.Notify.Receipts[len(e.Notify.Receipts)-1]
	if r.Kind != "withdrawal" || r.QuantityMg != -4000 || r.BalanceMg != 6000 {
		t.Fatalf("receipt %+v", r)
	}
	// The customer sees the finished request, without the code.
	g := e.Call(t, cust, "GET", base, "", nil)
	if g.Status != 200 || g.Str("status") != "completed" || g.Str("otp") != "" {
		t.Fatalf("get: %d %v", g.Status, g.Body)
	}
}

func TestWithdrawalPayoutTypes(t *testing.T) {
	e, staff, cust := fundedWorld(t, "9876510002")
	for _, p := range []struct{ typ, word string }{{"cash", "cash"}, {"coin", "coin"}, {"ornament_rebate", "ornament rebate"}} {
		cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, p.typ))
		if cr.Status != 201 || cr.Str("payout_type") != p.typ {
			t.Fatalf("%s: %d %v", p.typ, cr.Status, cr.Body)
		}
		base := "/v1/withdrawals/" + cr.Str("uuid")
		e.Call(t, staff, "POST", base+"/accept", "", nil)
		co := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp")})
		if co.Status != 200 || !strings.Contains(co.Str("note"), p.word) {
			t.Fatalf("%s: %d %v", p.typ, co.Status, co.Body)
		}
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 7000 {
		t.Fatalf("balance %d", got)
	}
	if r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "bank_transfer")); r.Status != 400 {
		t.Errorf("online payout accepted: %d", r.Status)
	}
}

func TestWithdrawalRejectsBadInput(t *testing.T) {
	e, _, cust := fundedWorld(t, "9876510003")
	for name, body := range map[string]map[string]any{
		"zero":      wd("gold", 0, "cash"),
		"negative":  wd("gold", -5, "cash"),
		"huge":      wd("gold", 20_000_000_000, "cash"),
		"bad metal": wd("copper", 100, "cash"),
	} {
		if r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), body); r.Status != 400 {
			t.Errorf("%s: %d %v", name, r.Status, r.Body)
		}
	}
	if r := e.Call(t, cust, "POST", "/v1/withdrawals", "", wd("gold", 100, "cash")); r.Status != 400 || r.ErrCode() != "idempotency_key_required" {
		t.Errorf("no key: %d %v", r.Status, r.Body)
	}
}

func TestWithdrawalOverWithdrawalRejected(t *testing.T) {
	e, staff, cust := fundedWorld(t, "9876510004")
	if r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 10_001, "cash")); r.Status != 422 || r.ErrCode() != "insufficient_balance" {
		t.Fatalf("over balance: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("silver", 1, "cash")); r.Status != 422 {
		t.Fatalf("no silver wallet: %d %v", r.Status, r.Body)
	}
	// Open requests hold metal: two requests for 6 g cannot both exist on a 10 g balance.
	first := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 6000, "cash"))
	if first.Status != 201 {
		t.Fatalf("%d %v", first.Status, first.Body)
	}
	if r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 6000, "cash")); r.Status != 422 {
		t.Fatalf("second hold: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 4000, "cash")); r.Status != 201 {
		t.Fatalf("remaining 4 g: %d %v", r.Status, r.Body)
	}
	// Rejecting the first frees its hold.
	if r := e.Call(t, staff, "POST", "/v1/withdrawals/"+first.Str("uuid")+"/reject", "", map[string]any{"reason": "customer left"}); r.Status != 200 {
		t.Fatalf("reject: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 6000, "cash")); r.Status != 201 {
		t.Fatalf("after reject: %d %v", r.Status, r.Body)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 10_000 {
		t.Fatalf("requests alone moved metal: %d", got)
	}
	// An expired request stops holding metal.
	e.Clock.Advance(31 * time.Minute)
	if r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 10_000, "cash")); r.Status != 201 {
		t.Fatalf("after expiry: %d %v", r.Status, r.Body)
	}
}

func TestWithdrawalCreateIsIdempotent(t *testing.T) {
	e, _, cust := fundedWorld(t, "9876510005")
	key := Key("same")
	first := e.Call(t, cust, "POST", "/v1/withdrawals", key, wd("gold", 3000, "coin"))
	again := e.Call(t, cust, "POST", "/v1/withdrawals", key, wd("gold", 3000, "coin"))
	if first.Status != 201 || again.Status != 200 || first.Str("uuid") != again.Str("uuid") {
		t.Fatalf("%d %v / %d %v", first.Status, first.Body, again.Status, again.Body)
	}
	if again.Str("otp") != "" {
		t.Fatal("a replay must not reveal the code again")
	}
	if n := e.Count(t, `SELECT count(*) FROM withdrawal_requests`); n != 1 {
		t.Fatalf("%d requests", n)
	}
	// The replay did not double the hold.
	if r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 7000, "cash")); r.Status != 201 {
		t.Fatalf("hold doubled: %d %v", r.Status, r.Body)
	}
	for name, body := range map[string]map[string]any{
		"other quantity": wd("gold", 3001, "coin"), "other payout": wd("gold", 3000, "cash"), "other metal": wd("silver", 3000, "coin"),
	} {
		if r := e.Call(t, cust, "POST", "/v1/withdrawals", key, body); r.Status != 409 {
			t.Errorf("%s: %d %v", name, r.Status, r.Body)
		}
	}
}

func TestWithdrawalCompleteIsIdempotentAndWritesOnce(t *testing.T) {
	e, staff, cust := fundedWorld(t, "9876510006")
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 2000, "cash"))
	base := "/v1/withdrawals/" + cr.Str("uuid")
	e.Call(t, staff, "POST", base+"/accept", "", nil)
	before := e.Count(t, `SELECT count(*) FROM ledger_entries`)

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp")}); r.Status != 200 {
				t.Errorf("complete: %d %v", r.Status, r.Body)
			}
		}()
	}
	wg.Wait()
	if n := e.Count(t, `SELECT count(*) FROM ledger_entries`); n != before+1 {
		t.Fatalf("%d entries written, want 1", n-before)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 8000 {
		t.Fatalf("balance %d", got)
	}
	// A replay needs the right code.
	if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": "000000"}); r.Status != 422 {
		t.Fatalf("replay with wrong code: %d", r.Status)
	}
}

func TestWithdrawalWrongExpiredAndLockedCodes(t *testing.T) {
	t.Run("order", func(t *testing.T) {
		e, staff, cust := fundedWorld(t, "9876510007")
		cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "cash"))
		base := "/v1/withdrawals/" + cr.Str("uuid")
		if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp")}); r.Status != 409 || r.ErrCode() != "not_accepted" {
			t.Fatalf("complete before accept: %d %v", r.Status, r.Body)
		}
		if e.BalanceMg(t, cust.UUID, "gold") != 10_000 {
			t.Fatal("debited")
		}
	})
	t.Run("wrong then right", func(t *testing.T) {
		e, staff, cust := fundedWorld(t, "9876510008")
		cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "cash"))
		base := "/v1/withdrawals/" + cr.Str("uuid")
		e.Call(t, staff, "POST", base+"/accept", "", nil)
		bad := "000000"
		if cr.Str("otp") == bad {
			bad = "111111"
		}
		for i := 0; i < 4; i++ {
			if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": bad}); r.Status != 422 || r.ErrCode() != "invalid_otp" {
				t.Fatalf("wrong %d: %d %v", i, r.Status, r.Body)
			}
		}
		if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp")}); r.Status != 200 {
			t.Fatalf("right code after 4 wrong: %d %v", r.Status, r.Body)
		}
	})
	t.Run("locked", func(t *testing.T) {
		e, staff, cust := fundedWorld(t, "9876510009")
		cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "cash"))
		base := "/v1/withdrawals/" + cr.Str("uuid")
		e.Call(t, staff, "POST", base+"/accept", "", nil)
		bad := "000000"
		if cr.Str("otp") == bad {
			bad = "111111"
		}
		for i := 0; i < 4; i++ {
			if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": bad}); r.Status != 422 {
				t.Fatalf("wrong %d: %d %v", i, r.Status, r.Body)
			}
		}
		// The fifth wrong code is the lockout: 429 on that call and on every call after it, even with the right code.
		if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": bad}); r.Status != 429 || r.ErrCode() != "otp_locked" {
			t.Fatalf("locking attempt: %d %v", r.Status, r.Body)
		}
		for _, otp := range []string{cr.Str("otp"), bad} {
			if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": otp}); r.Status != 429 || r.ErrCode() != "otp_locked" {
				t.Fatalf("after lockout: %d %v", r.Status, r.Body)
			}
		}
		if g := e.Call(t, staff, "GET", base, "", nil); g.Str("status") != "rejected" {
			t.Fatalf("status %v", g.Body)
		}
		if e.BalanceMg(t, cust.UUID, "gold") != 10_000 {
			t.Fatal("debited")
		}
	})
	t.Run("expired", func(t *testing.T) {
		e, staff, cust := fundedWorld(t, "9876510010")
		cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "cash"))
		base := "/v1/withdrawals/" + cr.Str("uuid")
		e.Call(t, staff, "POST", base+"/accept", "", nil)
		e.Clock.Advance(31 * time.Minute)
		if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp")}); r.Status != 410 {
			t.Fatalf("expired: %d %v", r.Status, r.Body)
		}
		if g := e.Call(t, staff, "GET", base, "", nil); g.Str("status") != "expired" {
			t.Fatalf("status %v", g.Body)
		}
		if e.BalanceMg(t, cust.UUID, "gold") != 10_000 {
			t.Fatal("debited")
		}
	})
}

func TestWithdrawalRejectThenCompleteFails(t *testing.T) {
	e, staff, cust := fundedWorld(t, "9876510011")
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "cash"))
	base := "/v1/withdrawals/" + cr.Str("uuid")
	e.Call(t, staff, "POST", base+"/accept", "", nil)
	if r := e.Call(t, staff, "POST", base+"/reject", "", nil); r.Status != 200 || r.Str("status") != "rejected" {
		t.Fatalf("reject: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp")}); r.Status != 409 {
		t.Fatalf("complete after reject: %d", r.Status)
	}
	if r := e.Call(t, staff, "POST", base+"/accept", "", nil); r.Status != 409 {
		t.Fatalf("accept after reject: %d", r.Status)
	}
	if e.BalanceMg(t, cust.UUID, "gold") != 10_000 {
		t.Fatal("debited")
	}
}

func TestWithdrawalNeedsAPriceToComplete(t *testing.T) {
	e, staff, cust := fundedWorld(t, "9876510012")
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "cash"))
	base := "/v1/withdrawals/" + cr.Str("uuid")
	e.Call(t, staff, "POST", base+"/accept", "", nil)
	e.Rates.SetAbsent(true)
	if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp")}); r.Status != 503 {
		t.Fatalf("no rate: %d %v", r.Status, r.Body)
	}
	if e.BalanceMg(t, cust.UUID, "gold") != 10_000 {
		t.Fatal("debited without a price")
	}
	e.Rates.SetAbsent(false)
	if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp")}); r.Status != 200 {
		t.Fatalf("after rates return: %d %v", r.Status, r.Body)
	}
}

func TestWithdrawalValueFollowsServerRate(t *testing.T) {
	e, staff, cust := fundedWorld(t, "9876510013")
	e.Rates.Rate = 700_000
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1500, "cash"))
	base := "/v1/withdrawals/" + cr.Str("uuid")
	e.Call(t, staff, "POST", base+"/accept", "", nil)
	// The body cannot carry a price: unknown fields are ignored.
	co := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp"), "rate_paise_g": 1, "value_paise": 1})
	if co.Status != 200 || co.Int("rate_paise_g") != 700_000 || co.Int("value_paise") != 1_050_000 {
		t.Fatalf("%d %v", co.Status, co.Body)
	}
}

func TestWithdrawalRoles(t *testing.T) {
	e, staff, cust := fundedWorld(t, "9876510014")
	acct := e.Staff(t, e.A, "acc@a.test", "accountant")
	if r := e.Call(t, staff, "POST", "/v1/withdrawals", Key("w"), wd("gold", 100, "cash")); r.Status != 403 {
		t.Errorf("staff create: %d", r.Status)
	}
	if r := e.CallTenant(t, e.A, "", "POST", "/v1/withdrawals", Key("w"), wd("gold", 100, "cash")); r.Status != 401 {
		t.Errorf("anonymous create: %d", r.Status)
	}
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "cash"))
	base := "/v1/withdrawals/" + cr.Str("uuid")
	for _, step := range []string{"accept", "complete", "reject"} {
		for _, s := range []Session{cust, acct} {
			if r := e.Call(t, s, "POST", base+"/"+step, "", map[string]any{"otp": cr.Str("otp")}); r.Status != 403 {
				t.Errorf("%s by non counter staff: %d", step, r.Status)
			}
		}
	}
	// An accountant can read the tenant's requests.
	l := e.Call(t, acct, "GET", "/v1/withdrawals?status=requested", "", nil)
	if items, _ := l.Body["withdrawals"].([]any); l.Status != 200 || len(items) != 1 {
		t.Fatalf("accountant list: %d %v", l.Status, l.Body)
	}
	if e.Call(t, staff, "GET", "/v1/withdrawals?status=nonsense", "", nil).Status != 400 {
		t.Error("bad status filter accepted")
	}
}

func TestWithdrawalCustomersSeeOnlyTheirOwn(t *testing.T) {
	e, staff, cust := fundedWorld(t, "9876510015")
	other := e.Customer(t, e.A, "9876510099")
	e.Fund(t, staff, other, "gold", 600_000)
	mine := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "cash"))
	theirs := e.Call(t, other, "POST", "/v1/withdrawals", Key("w"), wd("gold", 500, "cash"))
	if r := e.Call(t, other, "GET", "/v1/withdrawals/"+mine.Str("uuid"), "", nil); r.Status != 404 {
		t.Errorf("read another customer's request: %d", r.Status)
	}
	l := e.Call(t, cust, "GET", "/v1/withdrawals", "", nil)
	items, _ := l.Body["withdrawals"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["uuid"] != mine.Str("uuid") {
		t.Fatalf("customer list: %v", l.Body)
	}
	sl := e.Call(t, staff, "GET", "/v1/withdrawals", "", nil)
	if all, _ := sl.Body["withdrawals"].([]any); len(all) != 2 {
		t.Fatalf("staff list: %v", sl.Body)
	}
	_ = theirs
}

func TestWithdrawalTenantIsolation(t *testing.T) {
	e, staffA, custA := fundedWorld(t, "9876510016")
	staffB := e.Staff(t, e.B, "s@b.test", "owner")
	custB := e.Customer(t, e.B, "9876510016")
	e.Fund(t, staffB, custB, "gold", 6_000_000)

	cr := e.Call(t, custA, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "cash"))
	base := "/v1/withdrawals/" + cr.Str("uuid")
	e.Call(t, staffA, "POST", base+"/accept", "", nil)
	for _, step := range []string{"accept", "reject", "complete"} {
		if r := e.Call(t, staffB, "POST", base+"/"+step, "", map[string]any{"otp": cr.Str("otp")}); r.Status != 404 {
			t.Errorf("%s across tenants: %d %v", step, r.Status, r.Body)
		}
	}
	if r := e.Call(t, staffB, "GET", base, "", nil); r.Status != 404 {
		t.Errorf("read across tenants: %d", r.Status)
	}
	if r := e.Call(t, custB, "GET", base, "", nil); r.Status != 404 {
		t.Errorf("customer read across tenants: %d", r.Status)
	}
	if l := e.Call(t, staffB, "GET", "/v1/withdrawals", "", nil); l.Status != 200 {
		t.Errorf("list: %d", l.Status)
	} else if items, _ := l.Body["withdrawals"].([]any); len(items) != 0 {
		t.Errorf("tenant B lists %d of A's requests", len(items))
	}
	if r := e.CallTenant(t, e.B, custA.Token, "GET", "/v1/withdrawals", "", nil); r.Status != 401 {
		t.Errorf("token across tenants: %d", r.Status)
	}
	// Tenant B's own balance is untouched by A's flow.
	if got := e.BalanceMg(t, custB.UUID, "gold"); got != 10_000 {
		t.Errorf("B balance %d", got)
	}
}

func TestConcurrentWithdrawalRequestsCannotOverhold(t *testing.T) {
	e, _, cust := fundedWorld(t, "9876510017")
	const n = 25 // 25 requests of 1 g against a 10 g balance
	var wg sync.WaitGroup
	var mu sync.Mutex
	created := 0
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "cash"))
			switch r.Status {
			case 201:
				mu.Lock()
				created++
				mu.Unlock()
			case 422:
			default:
				t.Errorf("unexpected %d %v", r.Status, r.Body)
			}
		}()
	}
	wg.Wait()
	if created != 10 {
		t.Fatalf("%d requests created against a 10 g balance, want exactly 10", created)
	}
	if n := e.Count(t, `SELECT COALESCE(SUM(quantity_mg), 0) FROM withdrawal_requests`); n != 10_000 {
		t.Fatalf("held %d mg", n)
	}
}

func TestConcurrentCompletionsCannotOverdraw(t *testing.T) {
	e, staff, cust := fundedWorld(t, "9876510018")
	type req struct{ base, otp string }
	var reqs []req
	for i := 0; i < 10; i++ {
		cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "cash"))
		if cr.Status != 201 {
			t.Fatalf("setup %d: %d %v", i, cr.Status, cr.Body)
		}
		base := "/v1/withdrawals/" + cr.Str("uuid")
		e.Call(t, staff, "POST", base+"/accept", "", nil)
		reqs = append(reqs, req{base, cr.Str("otp")})
	}
	// Someone with direct database access removes nothing, but a second customer path could race: complete all at once.
	var wg sync.WaitGroup
	for _, r := range reqs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if c := e.Call(t, staff, "POST", r.base+"/complete", "", map[string]any{"otp": r.otp}); c.Status != 200 {
				t.Errorf("complete: %d %v", c.Status, c.Body)
			}
		}()
	}
	wg.Wait()
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 0 {
		t.Fatalf("balance %d, want 0", got)
	}
	if n := e.Count(t, `SELECT count(*) FROM ledger_entries WHERE quantity_mg < 0`); n != 10 {
		t.Fatalf("%d debits", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM (SELECT wallet_id FROM ledger_entries GROUP BY wallet_id HAVING SUM(quantity_mg) < 0) x`); n != 0 {
		t.Fatal("a wallet went negative")
	}
}

func TestLedgerIsNeverMutated(t *testing.T) {
	e, staff, cust := fundedWorld(t, "9876510019")
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "cash"))
	base := "/v1/withdrawals/" + cr.Str("uuid")
	e.Call(t, staff, "POST", base+"/accept", "", nil)
	e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp")})

	ctx := context.Background()
	for _, q := range []string{
		`UPDATE ledger_entries SET quantity_mg = 0`,
		`DELETE FROM ledger_entries`,
		`TRUNCATE ledger_entries`,
	} {
		// As the owner the trigger refuses; as the app role the grant refuses.
		if _, err := e.DB.Admin.Exec(ctx, q); err == nil {
			t.Errorf("owner ran %q", q)
		}
		err := e.DB.App.WithTenantTx(e.Ctx(e.A), func(ctx context.Context, tx pgxTx) error {
			_, err := tx.Exec(ctx, q)
			return err
		})
		if err == nil {
			t.Errorf("app role ran %q", q)
		}
	}
	// Balance is derived: it equals the sum of entries and nothing else stores it.
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 9000 {
		t.Fatalf("balance %d", got)
	}
	if n := e.Count(t, `SELECT count(*) FROM ledger_entries`); n != 2 {
		t.Fatalf("%d entries", n)
	}
}

func TestWithdrawalNoteIsTheSameEverywhere(t *testing.T) {
	e, staff, cust := fundedWorld(t, "9876530001")
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "coin"))
	base := "/v1/withdrawals/" + cr.Str("uuid")
	e.Call(t, staff, "POST", base+"/accept", "", nil)
	done := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp"), "note": "5 g coin"})
	if done.Status != 200 || !strings.Contains(done.Str("note"), "5 g coin") || !strings.Contains(done.Str("note"), "coin") {
		t.Fatalf("complete: %d %v", done.Status, done.Body)
	}
	want := done.Str("note")
	replay := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp")})
	get := e.Call(t, cust, "GET", base, "", nil)
	list := e.Call(t, staff, "GET", "/v1/withdrawals?status=completed", "", nil)
	items, _ := list.Body["withdrawals"].([]any)
	if replay.Str("note") != want || get.Str("note") != want || len(items) != 1 || items[0].(map[string]any)["note"] != want {
		t.Fatalf("notes differ:\ncomplete %q\nreplay   %q\nget      %q\nlist     %v", want, replay.Str("note"), get.Str("note"), items)
	}
	// An unfinished request has no debit note.
	open := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "coin"))
	if g := e.Call(t, cust, "GET", "/v1/withdrawals/"+open.Str("uuid"), "", nil); g.Str("note") != "" {
		t.Fatalf("note on an open request: %v", g.Body)
	}
}

func TestWithdrawalLongMultibyteNoteIsStored(t *testing.T) {
	e, staff, cust := fundedWorld(t, "9876530002")
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "cash"))
	base := "/v1/withdrawals/" + cr.Str("uuid")
	e.Call(t, staff, "POST", base+"/accept", "", nil)
	// 299 ASCII bytes then a 3 byte character straddling the 300 byte cut.
	note := strings.Repeat("a", 299) + "₹₹₹"
	r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp"), "note": note})
	if r.Status != 200 {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	if !utf8.ValidString(r.Str("note")) {
		t.Fatal("note is not valid UTF-8")
	}
}

func TestWithdrawalExpiryAndCodeComeBeforeThePrice(t *testing.T) {
	e, staff, cust := fundedWorld(t, "9876530003")
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "cash"))
	base := "/v1/withdrawals/" + cr.Str("uuid")
	e.Call(t, staff, "POST", base+"/accept", "", nil)
	e.Rates.SetAbsent(true)

	bad := "000000"
	if cr.Str("otp") == bad {
		bad = "111111"
	}
	// Wrong code with no price: still a wrong code, and it is counted.
	if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": bad}); r.Status != 422 || r.ErrCode() != "invalid_otp" {
		t.Fatalf("wrong code, no price: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT otp_attempts FROM withdrawal_requests WHERE uuid = $1::uuid`, cr.Str("uuid")); n != 1 {
		t.Fatalf("attempts %d", n)
	}
	// Right code with no price: only now the price is the problem.
	if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp")}); r.Status != 503 {
		t.Fatalf("right code, no price: %d %v", r.Status, r.Body)
	}
	// Expired with no price: gone, not unavailable.
	e.Clock.Advance(31 * time.Minute)
	if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp")}); r.Status != 410 {
		t.Fatalf("expired, no price: %d %v", r.Status, r.Body)
	}
	if e.BalanceMg(t, cust.UUID, "gold") != 10_000 {
		t.Fatal("debited")
	}
}

func TestWithdrawalOwnerCanRunEveryStaffStep(t *testing.T) {
	e, _, cust := fundedWorld(t, "9876530004")
	owner := e.Staff(t, e.A, "o@a.test", "owner")
	first := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "ornament_rebate"))
	base := "/v1/withdrawals/" + first.Str("uuid")
	if r := e.Call(t, owner, "POST", base+"/accept", "", nil); r.Status != 200 || r.Str("status") != "accepted" {
		t.Fatalf("accept: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, owner, "POST", base+"/complete", "", map[string]any{"otp": first.Str("otp")}); r.Status != 200 || r.Str("status") != "completed" {
		t.Fatalf("complete: %d %v", r.Status, r.Body)
	}
	second := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "cash"))
	if r := e.Call(t, owner, "POST", "/v1/withdrawals/"+second.Str("uuid")+"/reject", "", nil); r.Status != 200 || r.Str("status") != "rejected" {
		t.Fatalf("reject with no body: %d %v", r.Status, r.Body)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 9000 {
		t.Fatalf("balance %d", got)
	}
}

func TestWithdrawalAcceptAndRejectOnAnExpiredRequestAreGone(t *testing.T) {
	for _, step := range []string{"accept", "reject"} {
		e, staff, cust := fundedWorld(t, "9876530005")
		cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "cash"))
		base := "/v1/withdrawals/" + cr.Str("uuid")
		e.Clock.Advance(31 * time.Minute)
		if r := e.Call(t, staff, "POST", base+"/"+step, "", nil); r.Status != 410 || r.ErrCode() != "expired" {
			t.Fatalf("%s: %d %v", step, r.Status, r.Body)
		}
		if g := e.Call(t, staff, "GET", base, "", nil); g.Str("status") != "expired" {
			t.Fatalf("%s: status %v", step, g.Body)
		}
		// Once expired it is simply closed.
		if r := e.Call(t, staff, "POST", base+"/"+step, "", nil); r.Status != 409 {
			t.Fatalf("%s again: %d", step, r.Status)
		}
	}
}

func TestCounterCancelNeedsAStaffPrincipal(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876530006")
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	// The HTTP layer already keeps customers out; this is the service guard for direct callers.
	if _, err := e.Counter.Cancel(e.Ctx(e.A), cust.Principal, cr.Str("uuid"), "10.0.0.9"); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("customer principal: %v", err)
	}
	if _, err := e.Counter.Cancel(e.Ctx(e.A), auth.Principal{Type: auth.SubjectStaff}, cr.Str("uuid"), "10.0.0.9"); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("staff principal without id: %v", err)
	}
	if g := e.Call(t, staff, "GET", "/v1/counter/credits/"+cr.Str("uuid"), "", nil); g.Str("status") != "pending" {
		t.Fatalf("status %v", g.Body)
	}
	if e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'counter_credit_cancelled' AND actor_id IS NULL`) != 0 {
		t.Fatal("audit row without an actor")
	}
}
