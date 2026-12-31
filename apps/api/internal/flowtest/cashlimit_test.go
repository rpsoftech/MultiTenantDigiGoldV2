package flowtest

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

// createAndConfirm runs a whole counter credit and returns the two answers.
func createAndConfirm(t *testing.T, e *Env, staff, cust Session, amount, discount int64) (Resp, Resp) {
	t.Helper()
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("cash"), credit(cust, "gold", amount, discount))
	if cr.Status != 201 {
		return cr, Resp{}
	}
	code, _ := e.Notify.LastCode()
	return cr, e.Call(t, staff, "POST", "/v1/counter/credits/"+cr.Str("uuid")+"/confirm", "", map[string]any{"otp": code.OTP})
}

func istDay(t *testing.T, s string) time.Time {
	t.Helper()
	ts, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return ts
}

func TestDailyCashLimitBoundary(t *testing.T) {
	e := New(t)
	e.Clock.Set(istDay(t, "2026-03-10T06:00:00Z"))
	staff := e.Staff(t, e.A, "s@a.test", "owner")

	// One paisa below Rs 2,00,000 is fine. Exactly Rs 2,00,000 is not: section 269ST bars receiving that much.
	below := e.Customer(t, e.A, "9876520001")
	if cr, cf := createAndConfirm(t, e, staff, below, 19_999_999, 0); cr.Status != 201 || cf.Status != 200 {
		t.Fatalf("19,999,999: %d %v / %d %v", cr.Status, cr.Body, cf.Status, cf.Body)
	}
	exact := e.Customer(t, e.A, "9876520002")
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("cash"), credit(exact, "gold", 20_000_000, 0)); r.Status != 422 || r.ErrCode() != "daily_cash_limit" {
		t.Fatalf("20,000,000: %d %v", r.Status, r.Body)
	}
	if e.Count(t, `SELECT count(*) FROM counter_credit_requests WHERE customer_id = (SELECT id FROM customers WHERE uuid = $1::uuid)`, exact.UUID) != 0 {
		t.Fatal("a refused request was stored")
	}
	// The limit counts cash. A discount is not cash, so Rs 2,00,000 of metal with Re 1 off is Rs 1,99,999.
	disc := e.Customer(t, e.A, "9876520003")
	if cr, cf := createAndConfirm(t, e, staff, disc, 20_000_000, 1); cr.Status != 201 || cf.Status != 200 {
		t.Fatalf("discount: %d %v / %d %v", cr.Status, cr.Body, cf.Status, cf.Body)
	}
}

func TestDailyCashLimitAddsUpThroughTheDay(t *testing.T) {
	e := New(t)
	e.Clock.Set(istDay(t, "2026-03-10T06:00:00Z"))
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876520004")
	other := e.Customer(t, e.A, "9876520005")

	if cr, cf := createAndConfirm(t, e, staff, cust, 10_000_000, 0); cr.Status != 201 || cf.Status != 200 {
		t.Fatalf("first: %d %d", cr.Status, cf.Status)
	}
	// 10,000,000 + 10,000,000 reaches the limit.
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("cash"), credit(cust, "gold", 10_000_000, 0)); r.Status != 422 || r.ErrCode() != "daily_cash_limit" {
		t.Fatalf("second: %d %v", r.Status, r.Body)
	}
	// 10,000,000 + 9,999,999 stays below; after that nothing more fits that day, not even Rs 10.
	if cr, cf := createAndConfirm(t, e, staff, cust, 9_999_999, 0); cr.Status != 201 || cf.Status != 200 {
		t.Fatalf("second fits: %d %v / %d %v", cr.Status, cr.Body, cf.Status, cf.Body)
	}
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("cash"), credit(cust, "gold", 1000, 0)); r.Status != 422 || r.ErrCode() != "daily_cash_limit" {
		t.Fatalf("over: %d %v", r.Status, r.Body)
	}
	// Silver counts too: the limit is about the customer's cash, not the metal.
	body := credit(cust, "silver", 1000, 0)
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("cash"), body); r.Status != 422 || r.ErrCode() != "daily_cash_limit" {
		t.Fatalf("silver: %d %v", r.Status, r.Body)
	}
	// Another customer has their own limit.
	if cr, cf := createAndConfirm(t, e, staff, other, 15_000_000, 0); cr.Status != 201 || cf.Status != 200 {
		t.Fatalf("other customer: %d %d", cr.Status, cf.Status)
	}
}

func TestDailyCashLimitRollsOverAtIndianMidnight(t *testing.T) {
	e := New(t)
	// 18:29 UTC is 23:59 IST. 18:31 UTC is 00:01 IST the next day.
	e.Clock.Set(istDay(t, "2026-03-10T18:29:00Z"))
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876520006")
	if cr, cf := createAndConfirm(t, e, staff, cust, 19_999_999, 0); cr.Status != 201 || cf.Status != 200 {
		t.Fatalf("before midnight: %d %d", cr.Status, cf.Status)
	}
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("cash"), credit(cust, "gold", 1000, 0)); r.Status != 422 {
		t.Fatalf("same IST day: %d %v", r.Status, r.Body)
	}
	e.Clock.Advance(2 * time.Minute) // 00:01 IST, a new day
	if cr, cf := createAndConfirm(t, e, staff, cust, 19_999_999, 0); cr.Status != 201 || cf.Status != 200 {
		t.Fatalf("after midnight: %d %v / %d %v", cr.Status, cr.Body, cf.Status, cf.Body)
	}
}

func TestDailyCashLimitDayIsIndianNotUTC(t *testing.T) {
	e := New(t)
	// 23:30 UTC on the 9th is 05:00 IST on the 10th; 00:30 UTC on the 10th is 06:00 IST on the 10th: one Indian day.
	e.Clock.Set(istDay(t, "2026-03-09T23:30:00Z"))
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876520007")
	if cr, cf := createAndConfirm(t, e, staff, cust, 15_000_000, 0); cr.Status != 201 || cf.Status != 200 {
		t.Fatalf("first: %d %d", cr.Status, cf.Status)
	}
	e.Clock.Advance(time.Hour) // the UTC date changed, the Indian date did not
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("cash"), credit(cust, "gold", 15_000_000, 0)); r.Status != 422 || r.ErrCode() != "daily_cash_limit" {
		t.Fatalf("same IST day across UTC midnight: %d %v", r.Status, r.Body)
	}
}

func TestDailyCashLimitCountsOpenRequestsAndFreesCancelled(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876520008")
	first := e.Call(t, staff, "POST", "/v1/counter/credits", Key("cash"), credit(cust, "gold", 15_000_000, 0))
	if first.Status != 201 {
		t.Fatalf("%d %v", first.Status, first.Body)
	}
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("cash"), credit(cust, "gold", 6_000_000, 0)); r.Status != 422 || r.ErrCode() != "daily_cash_limit" {
		t.Fatalf("with an open request: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, staff, "POST", "/v1/counter/credits/"+first.Str("uuid")+"/cancel", "", nil); r.Status != 200 {
		t.Fatalf("cancel: %d", r.Status)
	}
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("cash"), credit(cust, "gold", 6_000_000, 0)); r.Status != 201 {
		t.Fatalf("after cancel: %d %v", r.Status, r.Body)
	}
}

func TestDailyCashLimitIsCheckedAgainAtConfirm(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876520009")
	a := e.Call(t, staff, "POST", "/v1/counter/credits", Key("cash"), credit(cust, "gold", 6_000_000, 0))
	codeA, _ := e.Notify.LastCode()
	b := e.Call(t, staff, "POST", "/v1/counter/credits", Key("cash"), credit(cust, "gold", 6_000_000, 0))
	codeB, _ := e.Notify.LastCode()
	if a.Status != 201 || b.Status != 201 {
		t.Fatalf("setup %d %d", a.Status, b.Status)
	}
	// The limit is lowered (it is configurable) while both wait: both together no longer fit.
	e.Counter.DailyCashLimitPaise = 10_000_000
	var wg sync.WaitGroup
	statuses := make([]int, 2)
	for i, c := range []struct {
		cr   Resp
		code string
	}{{a, codeA.OTP}, {b, codeB.OTP}} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := e.Call(t, staff, "POST", "/v1/counter/credits/"+c.cr.Str("uuid")+"/confirm", "", map[string]any{"otp": c.code})
			statuses[i] = r.Status
			if r.Status == 422 && r.ErrCode() != "daily_cash_limit" {
				t.Errorf("code %s", r.ErrCode())
			}
		}()
	}
	wg.Wait()
	if !(statuses[0] == 200 && statuses[1] == 422 || statuses[0] == 422 && statuses[1] == 200) {
		t.Fatalf("exactly one confirmation may pass: %v", statuses)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 10_000 {
		t.Fatalf("balance %d", got)
	}
}

func TestDailyCashLimitIgnoresAnExpiredPendingRequest(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876520010")
	first := e.Call(t, staff, "POST", "/v1/counter/credits", Key("cash"), credit(cust, "gold", 15_000_000, 0))
	if first.Status != 201 {
		t.Fatalf("%d %v", first.Status, first.Body)
	}
	// While its code is alive the request holds cash.
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("cash"), credit(cust, "gold", 6_000_000, 0)); r.Status != 422 || r.ErrCode() != "daily_cash_limit" {
		t.Fatalf("live request: %d %v", r.Status, r.Body)
	}
	// Once the code has expired the request can never be confirmed, so it frees the limit at Create.
	e.Clock.Advance(time.Hour)
	if e.Count(t, `SELECT count(*) FROM counter_credit_requests WHERE status = 'pending' AND otp_expires_at <= $1`, e.Clock.Now()) != 1 {
		t.Fatal("setup: the first request should be pending with an expired code")
	}
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("cash"), credit(cust, "gold", 6_000_000, 0)); r.Status != 201 {
		t.Fatalf("after expiry: %d %v", r.Status, r.Body)
	}
}

func TestConcurrentCreateWithOneKeyReplaysInsteadOfHittingTheLimit(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	for round := 0; round < 4; round++ {
		cust := e.Customer(t, e.A, fmt.Sprintf("98765300%02d", round))
		key := Key("same")
		// 15,000,000 alone fits; two of them would not, so a loser that counted the winner would be refused.
		body := credit(cust, "gold", 15_000_000, 0)
		const n = 6
		statuses := make([]int, n)
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				r := e.Call(t, staff, "POST", "/v1/counter/credits", key, body)
				statuses[i] = r.Status
			}()
		}
		wg.Wait()
		created := 0
		for _, s := range statuses {
			switch s {
			case 201:
				created++
			case 200:
			default:
				t.Fatalf("round %d: statuses %v", round, statuses)
			}
		}
		if created != 1 {
			t.Fatalf("round %d: %d created, want 1: %v", round, created, statuses)
		}
		if n := e.Count(t, `SELECT count(*) FROM counter_credit_requests WHERE idempotency_key = $1`, key); n != 1 {
			t.Fatalf("round %d: %d rows", round, n)
		}
	}
}

// Counter confirmation locks the customer, withdrawals lock the wallet and then take a key share lock on the
// customer through their foreign key. Those two orders must not deadlock.
func TestConfirmAndWithdrawalsOnOneCustomerNeverDeadlock(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876520011")
	if q := e.Fund(t, staff, cust, "gold", 6_000_000); q != 10_000 {
		t.Fatalf("funded %d mg", q)
	}
	for round := 0; round < 25; round++ {
		cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("dl"), credit(cust, "gold", 60_000, 0))
		code, _ := e.Notify.LastCode()
		old := e.Call(t, cust, "POST", "/v1/withdrawals", Key("dl"), wd("gold", 10, "cash"))
		if cr.Status != 201 || old.Status != 201 {
			t.Fatalf("setup: %d %v / %d %v", cr.Status, cr.Body, old.Status, old.Body)
		}
		oldBase := "/v1/withdrawals/" + old.Str("uuid")
		e.Call(t, staff, "POST", oldBase+"/accept", "", nil)

		var wg sync.WaitGroup
		results := make([]Resp, 6)
		run := func(i int, f func() Resp) {
			wg.Add(1)
			go func() { defer wg.Done(); results[i] = f() }()
		}
		run(0, func() Resp {
			return e.Call(t, staff, "POST", "/v1/counter/credits/"+cr.Str("uuid")+"/confirm", "", map[string]any{"otp": code.OTP})
		})
		run(1, func() Resp {
			return e.Call(t, staff, "POST", oldBase+"/complete", "", map[string]any{"otp": old.Str("otp")})
		})
		for i := 2; i < 6; i++ {
			run(i, func() Resp { return e.Call(t, cust, "POST", "/v1/withdrawals", Key("dl"), wd("gold", 10, "cash")) })
		}
		wg.Wait()
		for i, r := range results {
			if r.Status >= 500 {
				t.Fatalf("round %d call %d: %d %v", round, i, r.Status, r.Body)
			}
		}
		if results[0].Status != 200 || results[1].Status != 200 {
			t.Fatalf("round %d: confirm %d %v, complete %d %v", round, results[0].Status, results[0].Body, results[1].Status, results[1].Body)
		}
	}
}
