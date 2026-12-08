package flowtest

import (
	"sync"
	"testing"
)

// The wrong-code lockout for counter credits and withdrawals: MaxAttempts defaults to five, the fifth wrong code
// closes the request and answers 429 otp_locked, and nothing moves once it is closed.

const lockoutTries = 5 // otpgate.DefaultMaxAttempts

func wrongCodeFor(good string) string {
	if good == "000000" {
		return "111111"
	}
	return "000000"
}

func (e *Env) ledgerRows(t *testing.T) int {
	t.Helper()
	return e.Count(t, `SELECT count(*) FROM ledger_entries`)
}

// distinctAudited counts the audit rows of one action, and how many different attempt numbers they carry.
func (e *Env) distinctAudited(t *testing.T, action string) (rows, distinct int) {
	t.Helper()
	rows = e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = $1`, action)
	distinct = e.Count(t, `SELECT count(DISTINCT detail::jsonb ->> 'attempts') FROM audit_logs WHERE action = $1`, action)
	return rows, distinct
}

func TestCounterFourWrongCodesThenRightCodeConfirms(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500020")
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	good, _ := e.Notify.LastCode()
	bad := wrongCodeFor(good.OTP)
	path := "/v1/counter/credits/" + cr.Str("uuid") + "/confirm"
	for i := 0; i < lockoutTries-1; i++ {
		if r := e.Call(t, staff, "POST", path, "", map[string]any{"otp": bad}); r.Status != 422 || r.ErrCode() != "invalid_otp" {
			t.Fatalf("wrong %d: %d %v", i, r.Status, r.Body)
		}
	}
	if r := e.Call(t, staff, "POST", path, "", map[string]any{"otp": good.OTP}); r.Status != 200 {
		t.Fatalf("right code after %d wrong: %d %v", lockoutTries-1, r.Status, r.Body)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 1000 {
		t.Fatalf("balance %d", got)
	}
	if n := e.ledgerRows(t); n != 1 {
		t.Fatalf("%d ledger rows", n)
	}
}

func TestCounterLockoutMovesNothingAndIsAudited(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500021")
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	good, _ := e.Notify.LastCode()
	bad := wrongCodeFor(good.OTP)
	path := "/v1/counter/credits/" + cr.Str("uuid") + "/confirm"
	for i := 0; i < lockoutTries-1; i++ {
		e.Call(t, staff, "POST", path, "", map[string]any{"otp": bad})
	}
	if r := e.Call(t, staff, "POST", path, "", map[string]any{"otp": bad}); r.Status != 429 || r.ErrCode() != "otp_locked" {
		t.Fatalf("locking attempt: %d %v", r.Status, r.Body)
	}
	if g := e.Call(t, staff, "GET", "/v1/counter/credits/"+cr.Str("uuid"), "", nil); g.Str("status") != "cancelled" {
		t.Fatalf("status right after the lock %v", g.Body)
	}
	// The right code after the lock is refused and moves nothing.
	if r := e.Call(t, staff, "POST", path, "", map[string]any{"otp": good.OTP}); r.Status != 429 || r.ErrCode() != "otp_locked" {
		t.Fatalf("right code after lock: %d %v", r.Status, r.Body)
	}
	if n := e.ledgerRows(t); n != 0 {
		t.Fatalf("%d ledger rows after lockout", n)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 0 {
		t.Fatalf("balance %d", got)
	}
	if n := e.Count(t, `SELECT otp_attempts FROM counter_credit_requests`); n != lockoutTries {
		t.Fatalf("stored attempts %d", n)
	}
	// Every counted wrong code is audited once with its own number; the refused calls after the lock add nothing.
	if rows, distinct := e.distinctAudited(t, "counter_credit_wrong_code"); rows != lockoutTries || distinct != lockoutTries {
		t.Fatalf("audit rows %d, distinct attempts %d, want %d", rows, distinct, lockoutTries)
	}
}

func TestCounterConcurrentWrongCodesCannotSkipOrExceedTheLock(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500022")
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	good, _ := e.Notify.LastCode()
	bad := wrongCodeFor(good.OTP)
	path := "/v1/counter/credits/" + cr.Str("uuid") + "/confirm"

	const n = 20
	var wg sync.WaitGroup
	var mu sync.Mutex
	var wrong, locked int
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := e.Call(t, staff, "POST", path, "", map[string]any{"otp": bad})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case r.Status == 422 && r.ErrCode() == "invalid_otp":
				wrong++
			case r.Status == 429 && r.ErrCode() == "otp_locked":
				locked++
			default:
				t.Errorf("unexpected %d %v", r.Status, r.Body)
			}
		}()
	}
	wg.Wait()
	if wrong != lockoutTries-1 || locked != n-(lockoutTries-1) {
		t.Fatalf("%d wrong answers and %d locked, want %d and %d", wrong, locked, lockoutTries-1, n-(lockoutTries-1))
	}
	if got := e.Count(t, `SELECT otp_attempts FROM counter_credit_requests`); got != lockoutTries {
		t.Fatalf("stored attempts %d, want %d", got, lockoutTries)
	}
	if rows, distinct := e.distinctAudited(t, "counter_credit_wrong_code"); rows != lockoutTries || distinct != lockoutTries {
		t.Fatalf("audit rows %d, distinct %d", rows, distinct)
	}
	if r := e.Call(t, staff, "POST", path, "", map[string]any{"otp": good.OTP}); r.Status != 429 {
		t.Fatalf("right code after the race: %d", r.Status)
	}
	if n := e.ledgerRows(t); n != 0 {
		t.Fatalf("%d ledger rows", n)
	}
}

// acceptedWithdrawal returns a customer with 10 g, and an accepted 1 g request with its code.
func acceptedWithdrawal(t *testing.T, phone string) (e *Env, staff, cust Session, base, otp string) {
	t.Helper()
	e, staff, cust = fundedWorld(t, phone)
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 10_000, "cash"))
	if cr.Status != 201 {
		t.Fatalf("create: %d %v", cr.Status, cr.Body)
	}
	base = "/v1/withdrawals/" + cr.Str("uuid")
	if r := e.Call(t, staff, "POST", base+"/accept", "", nil); r.Status != 200 {
		t.Fatalf("accept: %d %v", r.Status, r.Body)
	}
	return e, staff, cust, base, cr.Str("otp")
}

func TestWithdrawalLockoutReleasesTheHoldAndMovesNothing(t *testing.T) {
	e, staff, cust, base, otp := acceptedWithdrawal(t, "9876510030")
	bad := wrongCodeFor(otp)
	rows := e.ledgerRows(t) // the funding entry only

	// The whole balance is held by the open request, so a second request is turned down.
	if r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w2"), wd("gold", 1000, "cash")); r.Status != 422 {
		t.Fatalf("second request while held: %d %v", r.Status, r.Body)
	}
	for i := 0; i < lockoutTries-1; i++ {
		e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": bad})
	}
	if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": bad}); r.Status != 429 || r.ErrCode() != "otp_locked" {
		t.Fatalf("locking attempt: %d %v", r.Status, r.Body)
	}
	// The locking call itself closes the request and frees the hold, before any later call can do it.
	if g := e.Call(t, staff, "GET", base, "", nil); g.Str("status") != "rejected" {
		t.Fatalf("status right after the lock %v", g.Body)
	}
	if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": otp}); r.Status != 429 || r.ErrCode() != "otp_locked" {
		t.Fatalf("right code after lock: %d %v", r.Status, r.Body)
	}
	// A withdrawal holds grams without writing the ledger, so there is nothing to reverse: the ledger is unchanged
	// and the hold is gone with the rejected status.
	if n := e.ledgerRows(t); n != rows {
		t.Fatalf("ledger rows %d, want %d", n, rows)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 10_000 {
		t.Fatalf("balance %d", got)
	}
	if g := e.Call(t, staff, "GET", base, "", nil); g.Str("status") != "rejected" {
		t.Fatalf("status %v", g.Body)
	}
	if n := e.Count(t, `SELECT otp_attempts FROM withdrawal_requests`); n != lockoutTries {
		t.Fatalf("stored attempts %d", n)
	}
	if r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w3"), wd("gold", 10_000, "cash")); r.Status != 201 {
		t.Fatalf("the full balance is not free after the lock: %d %v", r.Status, r.Body)
	}
	if rows, distinct := e.distinctAudited(t, "withdrawal_wrong_code"); rows != lockoutTries || distinct != lockoutTries {
		t.Fatalf("audit rows %d, distinct attempts %d, want %d", rows, distinct, lockoutTries)
	}
}

func TestWithdrawalConcurrentWrongCodesCannotSkipOrExceedTheLock(t *testing.T) {
	e, staff, cust, base, otp := acceptedWithdrawal(t, "9876510031")
	bad := wrongCodeFor(otp)

	const n = 20
	var wg sync.WaitGroup
	var mu sync.Mutex
	var wrong, locked int
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": bad})
			mu.Lock()
			defer mu.Unlock()
			switch {
			case r.Status == 422 && r.ErrCode() == "invalid_otp":
				wrong++
			case r.Status == 429 && r.ErrCode() == "otp_locked":
				locked++
			default:
				t.Errorf("unexpected %d %v", r.Status, r.Body)
			}
		}()
	}
	wg.Wait()
	if wrong != lockoutTries-1 || locked != n-(lockoutTries-1) {
		t.Fatalf("%d wrong answers and %d locked, want %d and %d", wrong, locked, lockoutTries-1, n-(lockoutTries-1))
	}
	if got := e.Count(t, `SELECT otp_attempts FROM withdrawal_requests`); got != lockoutTries {
		t.Fatalf("stored attempts %d, want %d", got, lockoutTries)
	}
	if rows, distinct := e.distinctAudited(t, "withdrawal_wrong_code"); rows != lockoutTries || distinct != lockoutTries {
		t.Fatalf("audit rows %d, distinct %d", rows, distinct)
	}
	if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": otp}); r.Status != 429 {
		t.Fatalf("right code after the race: %d", r.Status)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 10_000 {
		t.Fatalf("balance %d", got)
	}
}
