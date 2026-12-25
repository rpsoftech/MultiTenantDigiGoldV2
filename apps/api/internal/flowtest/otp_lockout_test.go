package flowtest

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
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

// auditedAttempts reads the audit rows of one action: how many, and the lowest and highest attempt number they carry.
func (e *Env) auditedAttempts(t *testing.T, action string) (rows, lo, hi, distinct int) {
	t.Helper()
	if err := e.DB.Admin.QueryRow(context.Background(),
		`SELECT count(*), COALESCE(min((detail::jsonb ->> 'attempts')::int), 0), COALESCE(max((detail::jsonb ->> 'attempts')::int), 0),
		        count(DISTINCT detail::jsonb ->> 'attempts')
		 FROM audit_logs WHERE action = $1`, action).Scan(&rows, &lo, &hi, &distinct); err != nil {
		t.Fatal(err)
	}
	return rows, lo, hi, distinct
}

// assertAuditedOneToMax fails unless there is exactly one audit row per attempt number 1..lockoutTries.
func (e *Env) assertAuditedOneToMax(t *testing.T, action string) {
	t.Helper()
	rows, lo, hi, distinct := e.auditedAttempts(t, action)
	if rows != lockoutTries || distinct != lockoutTries || lo != 1 || hi != lockoutTries {
		t.Fatalf("%s: %d rows, %d distinct attempts, range %d..%d, want one each for 1..%d", action, rows, distinct, lo, hi, lockoutTries)
	}
}

// callQuiet is Call for goroutines: it never touches t, so a transport error comes back to the test goroutine.
func (e *Env) callQuiet(s Session, method, path string, body any) (Resp, error) {
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(method, path, bytes.NewReader(b))
	req.Host = s.Tenant.Domain
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.Token)
	resp, err := e.App.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		return Resp{}, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return Resp{Status: resp.StatusCode, Body: m}, nil
}

// raceWrongCodes sends n wrong codes at once and checks that exactly lockoutTries-1 are told "invalid_otp" and the
// rest "otp_locked". Everything is judged on the test goroutine.
func (e *Env) raceWrongCodes(t *testing.T, staff Session, path, bad string, n int) {
	t.Helper()
	type result struct {
		r   Resp
		err error
	}
	out := make([]result, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[i].r, out[i].err = e.callQuiet(staff, "POST", path, map[string]any{"otp": bad})
		}()
	}
	wg.Wait()
	var wrong, locked int
	for i, o := range out {
		switch {
		case o.err != nil:
			t.Fatalf("call %d: %v", i, o.err)
		case o.r.Status == 422 && o.r.ErrCode() == "invalid_otp":
			wrong++
		case o.r.Status == 429 && o.r.ErrCode() == "otp_locked":
			locked++
		default:
			t.Fatalf("call %d: unexpected %d %v", i, o.r.Status, o.r.Body)
		}
	}
	if wrong != lockoutTries-1 || locked != n-(lockoutTries-1) {
		t.Fatalf("%d wrong answers and %d locked, want %d and %d", wrong, locked, lockoutTries-1, n-(lockoutTries-1))
	}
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
		if r := e.Call(t, staff, "POST", path, "", map[string]any{"otp": bad}); r.Status != 422 || r.ErrCode() != "invalid_otp" {
			t.Fatalf("wrong %d: %d %v", i, r.Status, r.Body)
		}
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
	e.assertAuditedOneToMax(t, "counter_credit_wrong_code")
}

func TestCounterConcurrentWrongCodesCannotSkipOrExceedTheLock(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500022")
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	good, _ := e.Notify.LastCode()
	bad := wrongCodeFor(good.OTP)
	path := "/v1/counter/credits/" + cr.Str("uuid") + "/confirm"

	e.raceWrongCodes(t, staff, path, bad, 20)
	if got := e.Count(t, `SELECT otp_attempts FROM counter_credit_requests`); got != lockoutTries {
		t.Fatalf("stored attempts %d, want %d", got, lockoutTries)
	}
	e.assertAuditedOneToMax(t, "counter_credit_wrong_code")
	if g := e.Call(t, staff, "GET", "/v1/counter/credits/"+cr.Str("uuid"), "", nil); g.Str("status") != "cancelled" {
		t.Fatalf("status after the race %v", g.Body)
	}
	if r := e.Call(t, staff, "POST", path, "", map[string]any{"otp": good.OTP}); r.Status != 429 || r.ErrCode() != "otp_locked" {
		t.Fatalf("right code after the race: %d %v", r.Status, r.Body)
	}
	if n := e.ledgerRows(t); n != 0 {
		t.Fatalf("%d ledger rows", n)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 0 {
		t.Fatalf("balance %d", got)
	}
}

// acceptedWithdrawal returns a customer with 10 g, and an accepted request for all 10 g with its code.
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
		if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": bad}); r.Status != 422 || r.ErrCode() != "invalid_otp" {
			t.Fatalf("wrong %d: %d %v", i, r.Status, r.Body)
		}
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
	e.assertAuditedOneToMax(t, "withdrawal_wrong_code")
}

func TestWithdrawalConcurrentWrongCodesCannotSkipOrExceedTheLock(t *testing.T) {
	e, staff, cust, base, otp := acceptedWithdrawal(t, "9876510031")
	bad := wrongCodeFor(otp)
	rows := e.ledgerRows(t)

	e.raceWrongCodes(t, staff, base+"/complete", bad, 20)
	if got := e.Count(t, `SELECT otp_attempts FROM withdrawal_requests`); got != lockoutTries {
		t.Fatalf("stored attempts %d, want %d", got, lockoutTries)
	}
	e.assertAuditedOneToMax(t, "withdrawal_wrong_code")
	if g := e.Call(t, staff, "GET", base, "", nil); g.Str("status") != "rejected" {
		t.Fatalf("status after the race %v", g.Body)
	}
	if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": otp}); r.Status != 429 || r.ErrCode() != "otp_locked" {
		t.Fatalf("right code after the race: %d %v", r.Status, r.Body)
	}
	if n := e.ledgerRows(t); n != rows {
		t.Fatalf("ledger rows %d, want %d", n, rows)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 10_000 {
		t.Fatalf("balance %d", got)
	}
	if r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w3"), wd("gold", 10_000, "cash")); r.Status != 201 {
		t.Fatalf("the hold is not released after the race: %d %v", r.Status, r.Body)
	}
}
