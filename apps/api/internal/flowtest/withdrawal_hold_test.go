package flowtest

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// plantCode stores a code of the test's choosing for the request. A held request is handed no code, so this is how a
// test has one that was valid before the review: the release must replace it, and a hold must answer before it is
// looked at.
func (e *Env) plantCode(t *testing.T, tn testutil.Tenant, requestUUID string) string {
	t.Helper()
	const code = "before-review" // never equal to a code the service makes
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE withdrawal_requests SET otp_hash = $1 WHERE uuid = $2::uuid`,
		auth.HashOTP(Secret, tn.ID, "withdrawal:"+requestUUID, code), requestUUID); err != nil {
		t.Fatal(err)
	}
	return code
}

// heldWorld is a fraudWorld with one request of 9 g out of the 10 g just bought: the fraud check holds it.
type heldWorld struct {
	e                  *Env
	staff, owner, cust Session
	uuid, oldOTP, base string
	flag               string
}

func holdOne(t *testing.T, phone string) heldWorld {
	t.Helper()
	e, staff, owner, cust := fraudWorld(t, phone)
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 9000, "cash"))
	if cr.Status != 201 || cr.Body["on_hold"] != true {
		t.Fatalf("create: %d %v", cr.Status, cr.Body)
	}
	f := flagByReason(t, flags(t, e, owner, ""), "withdrawal_recent_buy")
	return heldWorld{e: e, staff: staff, owner: owner, cust: cust, uuid: cr.Str("uuid"), oldOTP: e.plantCode(t, e.A, cr.Str("uuid")),
		base: "/v1/withdrawals/" + cr.Str("uuid"), flag: f["uuid"].(string)}
}

func (w heldWorld) resolve(t *testing.T, owner Session, flag, resolution string) Resp {
	t.Helper()
	r := w.e.Call(t, owner, "POST", fraudPath+"/flags/"+flag+"/resolve", "", map[string]any{"resolution": resolution, "note": "checked"})
	if r.Status != 200 {
		t.Fatalf("%s: %d %v", resolution, r.Status, r.Body)
	}
	return r
}

func (w heldWorld) status(t *testing.T) (s string) {
	t.Helper()
	if err := w.e.DB.Admin.QueryRow(context.Background(), `SELECT status::text FROM withdrawal_requests WHERE uuid = $1::uuid`, w.uuid).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

// later signs staff, owner and customer in again: the clock has moved past their sessions.
func (w heldWorld) later(t *testing.T, d time.Duration, tag string) heldWorld {
	t.Helper()
	w.e.Clock.Advance(d)
	w.staff = w.e.Staff(t, w.e.A, "staff-"+tag+"@a.test", "counter_staff")
	w.owner = w.e.Staff(t, w.e.A, "owner-"+tag+"@a.test", "owner")
	phone := ""
	if err := w.e.DB.Admin.QueryRow(context.Background(), `SELECT phone FROM customers WHERE uuid = $1::uuid`, w.cust.UUID).Scan(&phone); err != nil {
		t.Fatal(err)
	}
	w.cust = w.e.Customer(t, w.e.A, phone)
	return w
}

func (w heldWorld) scan(t *testing.T) {
	t.Helper()
	if _, err := w.e.Fraud.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func (e *Env) kindCount(kind string) (n int) {
	for _, k := range e.messageKinds() {
		if k == kind {
			n++
		}
	}
	return n
}

func (e *Env) codes() int { return e.Notify.CodeCount(notify.PurposeWithdrawal) }

// A release always issues a new code, so a request held when it is made gets none: not in the answer, not by message,
// and nothing stays behind to be sent.
func TestAHeldRequestHandsOutNoCodeUntilItIsReleased(t *testing.T) {
	e, staff, owner, cust := fraudWorld(t, "9876531040")
	key := Key("w")
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", key, wd("gold", 9000, "cash"))
	if _, has := cr.Body["otp"]; cr.Status != 201 || cr.Body["on_hold"] != true || has {
		t.Fatalf("held create: %d %v", cr.Status, cr.Body)
	}
	if again := e.Call(t, cust, "POST", "/v1/withdrawals", key, wd("gold", 9000, "cash")); again.Status != 200 || again.Str("otp") != "" || again.Body["on_hold"] != true {
		t.Fatalf("replay: %d %v", again.Status, again.Body)
	}
	if n := e.codes(); n != 0 {
		t.Fatalf("codes sent for a held request: %d", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM events WHERE event_type = 'otp.withdrawal'`); n != 0 {
		t.Fatalf("code events: %d", n)
	}
	if _, found, err := e.Events.Store.Get(context.Background(), cr.Str("uuid")); err != nil || found {
		t.Fatalf("the code of a held request is still waiting: %v %v", found, err)
	}

	f := flagByReason(t, flags(t, e, owner, ""), "withdrawal_recent_buy")
	heldWorld{e: e}.resolve(t, owner, f["uuid"].(string), "dismissed")
	if n := e.codes(); n != 1 {
		t.Fatalf("codes sent by the release: %d", n)
	}
	code, _ := e.Notify.LastCode()
	base := "/v1/withdrawals/" + cr.Str("uuid")
	if r := e.Call(t, staff, "POST", base+"/accept", "", nil); r.Status != 200 {
		t.Fatalf("accept: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": code.OTP}); r.Status != 200 || r.Str("status") != "completed" {
		t.Fatalf("complete: %d %v", r.Status, r.Body)
	}

	// A request the check lets through gets its code in both places, as before.
	free := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 500, "cash"))
	if free.Status != 201 || free.Body["on_hold"] != false || len(free.Str("otp")) != 6 {
		t.Fatalf("a request that is not held: %d %v", free.Status, free.Body)
	}
	sent, _ := e.Notify.LastCode()
	if e.codes() != 2 || sent.OTP != free.Str("otp") {
		t.Fatalf("its code by message: %d sent", e.codes())
	}
}

func TestAHoldLiftedAfterTheTimeLimitStillEndsAtTheCounter(t *testing.T) {
	w := holdOne(t, "9876531001")
	e := w.e
	e.Clock.Advance(31 * time.Minute)

	q := e.Call(t, w.staff, "GET", "/v1/admin/withdrawals", "", nil)
	if items, _ := q.Body["items"].([]any); len(items) != 1 || items[0].(map[string]any)["on_hold"] != true {
		t.Fatalf("a held request stays in the queue: %v", q.Body)
	}
	if g := e.Call(t, w.cust, "GET", w.base, "", nil); g.Body["on_hold"] != true || g.Str("status") != "requested" {
		t.Fatalf("customer sees under review: %v", g.Body)
	}
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE withdrawal_requests SET otp_attempts = 3 WHERE uuid = $1::uuid`, w.uuid); err != nil {
		t.Fatal(err)
	}
	sent := e.codes()

	w.resolve(t, w.owner, w.flag, "dismissed")

	if n := e.codes(); n != sent+1 {
		t.Fatalf("codes sent after release: %d", n-sent)
	}
	code, _ := e.Notify.LastCode()
	if code.Purpose != notify.PurposeWithdrawal || code.Phone != "9876531001" {
		t.Fatalf("code: %+v", code.Purpose)
	}
	if n := e.kindCount(notify.KindWithdrawalReleased); n != 1 {
		t.Fatalf("released messages: %d", n)
	}
	g := e.Call(t, w.cust, "GET", w.base, "", nil)
	until, err := time.Parse(time.RFC3339, g.Str("expires_at"))
	if g.Body["on_hold"] != false || err != nil || !until.Equal(e.Clock.Now().Add(30*time.Minute)) {
		t.Fatalf("a fresh time limit: %v", g.Body)
	}
	if n := e.Count(t, `SELECT otp_attempts FROM withdrawal_requests WHERE uuid = $1::uuid`, w.uuid); n != 0 {
		t.Fatalf("attempts start again: %d", n)
	}

	if r := e.Call(t, w.staff, "POST", w.base+"/accept", "", nil); r.Status != 200 {
		t.Fatalf("accept: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, w.staff, "POST", w.base+"/complete", "", map[string]any{"otp": w.oldOTP}); r.Status != 422 || r.ErrCode() != "invalid_otp" {
		t.Fatalf("the old code: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, w.staff, "POST", w.base+"/complete", "", map[string]any{"otp": code.OTP}); r.Status != 200 || r.Str("status") != "completed" {
		t.Fatalf("complete: %d %v", r.Status, r.Body)
	}
	if b := e.BalanceMg(t, w.cust.UUID, "gold"); b != 1000 {
		t.Fatalf("balance: %d", b)
	}
}

func TestTheMetalOfAHeldRequestCannotBePromisedTwice(t *testing.T) {
	w := holdOne(t, "9876531002")
	w = w.later(t, 72*time.Hour, "d3")
	if r := w.e.Call(t, w.cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 2000, "cash")); r.Status != 422 || r.ErrCode() != "insufficient_balance" {
		t.Fatalf("second promise of the same metal: %d %v", r.Status, r.Body)
	}
}

func TestALargerRequestAfterADismissalIsCheckedAgain(t *testing.T) {
	w := holdOne(t, "9876531003")
	w.resolve(t, w.owner, w.flag, "dismissed")
	if r := w.e.Call(t, w.staff, "POST", w.base+"/reject", "", nil); r.Status != 200 {
		t.Fatalf("reject: %d %v", r.Status, r.Body)
	}
	r := w.e.Call(t, w.cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 9500, "cash"))
	if r.Status != 201 || r.Body["on_hold"] != true {
		t.Fatalf("the larger request: %d %v", r.Status, r.Body)
	}
}

func TestAConfirmedRequestStaysBlockedAndFreesTheMetalAtItsTimeLimit(t *testing.T) {
	w := holdOne(t, "9876531004")
	e := w.e
	e.Clock.Advance(time.Minute)
	codes := e.codes()
	w.resolve(t, w.owner, w.flag, "confirmed")
	if r := e.Call(t, w.staff, "POST", w.base+"/accept", "", nil); r.Status != 409 || r.ErrCode() != "on_hold" {
		t.Fatalf("accept: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, w.cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 2000, "cash")); r.Status != 422 {
		t.Fatalf("reserved until the time limit: %d %v", r.Status, r.Body)
	}
	e.Clock.Advance(30 * time.Minute)
	if r := e.Call(t, w.staff, "POST", w.base+"/complete", "", map[string]any{"otp": w.oldOTP}); r.Status != 410 && r.ErrCode() != "on_hold" && r.ErrCode() != "not_open" {
		t.Fatalf("complete a blocked request: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, w.cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 2000, "cash")); r.Status != 201 {
		t.Fatalf("free after the time limit: %d %v", r.Status, r.Body)
	}
	w.scan(t)
	if n := e.kindCount(notify.KindWithdrawalReviewClosed); n != 0 {
		t.Fatalf("a decided request is not reported as never reviewed: %d", n)
	}
	if e.codes() != codes+1 || e.BalanceMg(t, w.cust.UUID, "gold") != 10_000 { // the one code is the second request's
		t.Fatalf("codes %d, balance %d", e.codes()-codes, e.BalanceMg(t, w.cust.UUID, "gold"))
	}
}

func TestConfirmingLateClosesTheRequestAtOnce(t *testing.T) {
	w := holdOne(t, "9876531005")
	w = w.later(t, 48*time.Hour, "d2")
	w.resolve(t, w.owner, w.flag, "confirmed")
	if s := w.status(t); s != "expired" {
		t.Fatalf("status: %s", s)
	}
	if r := w.e.Call(t, w.cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 2000, "cash")); r.Status != 201 {
		t.Fatalf("the metal is free: %d %v", r.Status, r.Body)
	}
}

func TestAHeldRequestNobodyDecidesIsClosedAfterSevenDays(t *testing.T) {
	w := holdOne(t, "9876531006")
	e := w.e
	w = w.later(t, 7*24*time.Hour-time.Hour, "d6")
	w.scan(t)
	if s := w.status(t); s != "requested" || e.kindCount(notify.KindWithdrawalReviewClosed) != 0 {
		t.Fatalf("closed too early: %s", s)
	}
	w = w.later(t, time.Hour, "d7")
	w.scan(t)
	w.scan(t)
	if s := w.status(t); s != "expired" {
		t.Fatalf("status: %s", s)
	}
	if n := e.kindCount(notify.KindWithdrawalReviewClosed); n != 1 {
		t.Fatalf("closed messages: %d", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'withdrawal_expired' AND actor_type = 'system'`); n != 1 {
		t.Fatalf("audit rows: %d", n)
	}
	// Dismissing afterwards does not bring it back.
	codes := e.codes()
	w.resolve(t, w.owner, w.flag, "dismissed")
	if s := w.status(t); s != "expired" || e.codes() != codes || e.kindCount(notify.KindWithdrawalReleased) != 0 {
		t.Fatalf("revived: %s", s)
	}
	if r := e.Call(t, w.cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 2000, "cash")); r.Status != 201 {
		t.Fatalf("the metal is free: %d %v", r.Status, r.Body)
	}
}

// Whoever finds the overdue request first tells the customer: the counter or a late dismissal, before the job.
func TestAnOverdueHeldRequestFoundByAPersonStillTellsTheCustomer(t *testing.T) {
	for name, touch := range map[string]func(t *testing.T, w heldWorld){
		"accept": func(t *testing.T, w heldWorld) {
			if r := w.e.Call(t, w.staff, "POST", w.base+"/accept", "", nil); r.Status != 410 {
				t.Fatalf("accept: %d %v", r.Status, r.Body)
			}
		},
		"complete": func(t *testing.T, w heldWorld) {
			if r := w.e.Call(t, w.staff, "POST", w.base+"/complete", "", map[string]any{"otp": w.oldOTP}); r.Status != 410 {
				t.Fatalf("complete: %d %v", r.Status, r.Body)
			}
		},
		"dismiss": func(t *testing.T, w heldWorld) { w.resolve(t, w.owner, w.flag, "dismissed") },
	} {
		t.Run(name, func(t *testing.T) {
			w := holdOne(t, "9876531007").later(t, 8*24*time.Hour, "d8")
			touch(t, w)
			w.scan(t)
			if s := w.status(t); s != "expired" || w.e.kindCount(notify.KindWithdrawalReviewClosed) != 1 {
				t.Fatalf("status %s, messages %d", s, w.e.kindCount(notify.KindWithdrawalReviewClosed))
			}
		})
	}
}

// slowDecisions keeps every decision's transaction open for a moment after it did its work (the resolved event is
// written last), so decisions made together overlap: neither sees the other's flag resolved unless it waits for it.
func slowDecisions(t *testing.T, e *Env) {
	t.Helper()
	if _, err := e.DB.Admin.Exec(context.Background(), `
CREATE FUNCTION slow_decision() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_sleep(0.5); RETURN NEW; END $$;
CREATE TRIGGER slow_decision BEFORE INSERT ON events FOR EACH ROW WHEN (NEW.event_type = 'fraud.flag.resolved')
EXECUTE FUNCTION slow_decision();`); err != nil {
		t.Fatal(err)
	}
}

// twoFlags holds one request with two flags: it is large and it is most of what was just bought.
func twoFlags(t *testing.T, phone string) (heldWorld, []string) {
	t.Helper()
	e, staff, owner, cust := fraudWorld(t, phone)
	if r := e.Call(t, owner, "PUT", fraudPath+"/settings", "", map[string]any{"settings": map[string]any{"withdrawal": map[string]any{"gold_large_mg": 5000}}, "note": "low"}); r.Status != 200 {
		t.Fatalf("settings: %d %v", r.Status, r.Body)
	}
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 9000, "cash"))
	fl := flags(t, e, owner, "")
	if cr.Status != 201 || len(fl) != 2 {
		t.Fatalf("create: %d %v, flags %v", cr.Status, cr.Body, fl)
	}
	w := heldWorld{e: e, staff: staff, owner: owner, cust: cust, uuid: cr.Str("uuid"), base: "/v1/withdrawals/" + cr.Str("uuid")}
	return w, []string{fl[0]["uuid"].(string), fl[1]["uuid"].(string)}
}

func TestTheRequestIsReleasedByTheLastDismissalOnly(t *testing.T) {
	w, fl := twoFlags(t, "9876531008")
	codes := w.e.codes()
	w.resolve(t, w.owner, fl[0], "dismissed")
	if r := w.e.Call(t, w.staff, "POST", w.base+"/accept", "", nil); r.Status != 409 || r.ErrCode() != "on_hold" {
		t.Fatalf("one flag left: %d %v", r.Status, r.Body)
	}
	if w.e.codes() != codes || w.e.kindCount(notify.KindWithdrawalReleased) != 0 {
		t.Fatal("released with a flag still holding")
	}
	w.resolve(t, w.owner, fl[1], "dismissed")
	if w.e.codes() != codes+1 || w.e.kindCount(notify.KindWithdrawalReleased) != 1 {
		t.Fatal("not released by the last dismissal")
	}
}

func TestTwoOwnersDismissingAtOnceReleaseOnce(t *testing.T) {
	w, fl := twoFlags(t, "9876531009")
	e := w.e
	slowDecisions(t, e)
	second := e.Staff(t, e.A, "owner2@a.test", "owner")
	codes := e.codes()
	together(t, e, []Session{w.owner, second}, func(i int) (string, map[string]any) {
		return fraudPath + "/flags/" + fl[i] + "/resolve", map[string]any{"resolution": "dismissed", "note": "ok"}
	})
	if g := e.Call(t, w.cust, "GET", w.base, "", nil); g.Body["on_hold"] != false {
		t.Fatalf("still held: %v", g.Body)
	}
	if e.codes() != codes+1 || e.kindCount(notify.KindWithdrawalReleased) != 1 {
		t.Fatalf("codes %d, messages %d", e.codes()-codes, e.kindCount(notify.KindWithdrawalReleased))
	}
}

// together sends one POST per session at the same moment and expects each to answer 200.
func together(t *testing.T, e *Env, who []Session, req func(i int) (string, map[string]any)) {
	t.Helper()
	var wg sync.WaitGroup
	got := make([]Resp, len(who))
	errs := make([]error, len(who))
	for i := range who {
		wg.Add(1)
		go func() {
			defer wg.Done()
			path, body := req(i)
			got[i], errs[i] = e.TryCall(who[i], "POST", path, "", body)
		}()
	}
	wg.Wait()
	for i := range who {
		if errs[i] != nil || got[i].Status != 200 {
			t.Fatalf("call %d: %v %d %v", i, errs[i], got[i].Status, got[i].Body)
		}
	}
}

func TestReleaseAgainstRejectLeavesTheRequestRejected(t *testing.T) {
	for i, order := range []string{"release first", "reject first"} {
		t.Run(order, func(t *testing.T) {
			w := holdOne(t, "987653101"+string(rune('0'+i)))
			e := w.e
			dismiss := func() Resp { return w.resolve(t, w.owner, w.flag, "dismissed") }
			reject := func() Resp {
				return e.Call(t, w.staff, "POST", w.base+"/reject", "", map[string]any{"reason": "customer left"})
			}
			if order == "release first" {
				slowDecisions(t, e)
				done := make(chan error, 1)
				go func() {
					r, err := e.TryCall(w.owner, "POST", fraudPath+"/flags/"+w.flag+"/resolve", "", map[string]any{"resolution": "dismissed", "note": "ok"})
					if err == nil && r.Status != 200 {
						err = fmt.Errorf("dismiss: %d %v", r.Status, r.Body)
					}
					done <- err
				}()
				time.Sleep(200 * time.Millisecond) // the dismissal holds the request's row by now
				if r := reject(); r.Status != 200 {
					t.Fatalf("reject: %d %v", r.Status, r.Body)
				}
				if err := <-done; err != nil {
					t.Fatal(err)
				}
			} else {
				if r := reject(); r.Status != 200 {
					t.Fatalf("reject: %d %v", r.Status, r.Body)
				}
				codes := e.codes()
				dismiss()
				if e.codes() != codes || e.kindCount(notify.KindWithdrawalReleased) != 0 {
					t.Fatal("a rejected request was released")
				}
			}
			if s := w.status(t); s != "rejected" {
				t.Fatalf("status: %s", s)
			}
			if r := e.Call(t, w.cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 2000, "cash")); r.Status != 201 {
				t.Fatalf("the metal is free: %d %v", r.Status, r.Body)
			}
		})
	}
}

// A dismissal and the closing job at the same moment: exactly one outcome, whatever wins.
func TestReleaseAgainstExpiry(t *testing.T) {
	for i, at := range []time.Duration{7*24*time.Hour - time.Second, 7 * 24 * time.Hour} {
		t.Run(at.String(), func(t *testing.T) {
			w := holdOne(t, "987653102"+string(rune('0'+i))).later(t, at, "edge")
			e := w.e
			codes := e.codes()
			var wg sync.WaitGroup
			var scanErr error
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, scanErr = e.Fraud.Scan(context.Background())
			}()
			w.resolve(t, w.owner, w.flag, "dismissed")
			wg.Wait()
			if scanErr != nil {
				t.Fatal(scanErr)
			}
			closed, released := e.kindCount(notify.KindWithdrawalReviewClosed), e.kindCount(notify.KindWithdrawalReleased)
			if at < 7*24*time.Hour {
				if w.status(t) != "requested" || released != 1 || closed != 0 || e.codes() != codes+1 {
					t.Fatalf("status %s released %d closed %d", w.status(t), released, closed)
				}
			} else if w.status(t) != "expired" || released != 0 || closed != 1 || e.codes() != codes {
				t.Fatalf("status %s released %d closed %d", w.status(t), released, closed)
			}
		})
	}
}

// The counter can never finish a held request with the code from before the review, even while it is being lifted.
func TestTheOldCodeNeverCompletesAReleasedRequest(t *testing.T) {
	w := holdOne(t, "9876531030")
	e := w.e
	var wg sync.WaitGroup
	done := make(chan struct{})
	var completed int
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 4; i++ { // fewer than the wrong codes that close a request
			_, _ = e.TryCall(w.staff, "POST", w.base+"/accept", "", nil)
			if r, err := e.TryCall(w.staff, "POST", w.base+"/complete", "", map[string]any{"otp": w.oldOTP}); err == nil && r.Status == 200 {
				completed++
			}
		}
		close(done)
	}()
	w.resolve(t, w.owner, w.flag, "dismissed")
	<-done
	wg.Wait()
	if completed != 0 || e.BalanceMg(t, w.cust.UUID, "gold") != 10_000 {
		t.Fatalf("the old code completed the request %d times", completed)
	}
}
