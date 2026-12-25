package sip_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sip"
)

// sip.executed and sip.failed: one event per run, saved with the change that closes it (docs/webhooks.md).

func (w *world) executed() []sip.ExecutedPayload {
	return sipEvents[sip.ExecutedPayload](w, sip.EventExecuted)
}
func (w *world) failed() []sip.FailedPayload {
	return sipEvents[sip.FailedPayload](w, sip.EventFailed)
}

func sipEvents[T any](w *world, eventType string) []T {
	w.t.Helper()
	rows, err := w.d.Admin.Query(context.Background(), `SELECT payload FROM events WHERE event_type = $1 ORDER BY id`, eventType)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		var (
			raw []byte
			p   T
		)
		if err := rows.Scan(&raw); err != nil {
			w.t.Fatal(err)
		}
		if err := json.Unmarshal(raw, &p); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func minutes(n int) time.Duration { return time.Duration(n) * time.Minute }

func (w *world) exec(sql string) {
	w.t.Helper()
	if _, err := w.d.Admin.Exec(context.Background(), sql); err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) wantEvents(executed, failed int) {
	w.t.Helper()
	if e, f := w.executed(), w.failed(); len(e) != executed || len(f) != failed {
		w.t.Fatalf("%d executed and %d failed events, want %d and %d: %+v %+v", len(e), len(f), executed, failed, e, f)
	}
}

func TestPendingDebitSendsNothingUntilItIsDecided(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", rupees1000, daily("10:00"))
	answer := sip.ChargeResult{Status: sip.ChargePending}
	w.fake.Script = func(_ sip.ChargeRequest, call int) (sip.ChargeResult, error) {
		if call == 1 {
			return sip.ChargeResult{}, errors.New("gateway timeout")
		}
		return answer, nil
	}
	w.at(ist(2026, 12, 7, 10, 5))
	for range 3 {
		w.tick()
	}
	w.wantEvents(0, 0) // tries are not failures

	answer = sip.ChargeResult{Status: sip.ChargeFailed, FailureCode: "insufficient_funds"}
	for range 3 {
		w.tick()
	}
	w.wantEvents(0, 1)
	got := w.failed()[0]
	if got.SIPUUID != s.UUID || got.CustomerUUID != c.UUID || got.Metal != "gold" || got.AmountPaise != rupees1000 ||
		got.Outcome != sip.RunFailed || !got.ScheduledFor.Equal(ist(2026, 12, 7, 10, 0)) || got.FailedAt.IsZero() {
		t.Fatalf("event: %+v", got)
	}

	// The next day's debit works: one executed event, and reruns add nothing.
	answer = sip.ChargeResult{Status: sip.ChargeSucceeded}
	w.at(ist(2026, 12, 8, 10, 5))
	for range 3 {
		w.tick()
	}
	w.wantEvents(1, 1)
	ok := w.executed()[0]
	if ok.SIPUUID != s.UUID || ok.CustomerUUID != c.UUID || ok.AmountPaise != rupees1000 || ok.QuantityMg != wantQty(t, rupees1000) ||
		w.count(`SELECT count(*) FROM transactions WHERE uuid = $1::uuid`, ok.TransactionUUID) != 1 {
		t.Fatalf("event: %+v", ok)
	}
}

func TestMoneyGivenBackIsOneFailedEventOnceItIsRefunded(t *testing.T) {
	w := newWorld(t)
	w.svc.MaxChargeAttempts = 1
	w.create(w.customer(w.tn, "9876500001"), "k", rupees1000, daily("10:00"))
	w.fake.Script = func(sip.ChargeRequest, int) (sip.ChargeResult, error) {
		w.clock.Advance(minutes(5))
		w.rates.set(func(r *rates) { r.absent = true })
		return sip.ChargeResult{Status: sip.ChargeSucceeded}, nil
	}
	w.fake.RefundErr = errors.New("gateway down")
	w.at(ist(2026, 12, 7, 10, 5))
	for range 3 {
		w.tick()
	}
	w.wantEvents(0, 0) // the run is still open while the money is held
	w.fake.RefundErr = nil
	for range 3 {
		w.clock.Advance(minutes(20)) // past the wait of a failing run
		w.tick()
	}
	w.wantEvents(0, 1)
}

func TestMissedRunsSendOneFailedEventEach(t *testing.T) {
	w := newWorld(t)
	w.create(w.customer(w.tn, "9876500001"), "k", rupees1000, daily("10:00"))
	// The scheduler was down Monday to Wednesday: three runs are given up as they are planned.
	w.at(ist(2026, 12, 10, 8, 0))
	w.tick()
	w.tick()
	w.wantEvents(0, 3)
	// Thursday's run was planned in time and found too late.
	w.at(ist(2026, 12, 10, 18, 0))
	w.tick()
	w.tick()
	got := w.failed()
	if len(got) < 4 {
		t.Fatalf("events: %+v", got)
	}
	for i, f := range got[:4] {
		if f.Outcome != sip.RunSkippedLate || !f.ScheduledFor.Equal(ist(2026, 12, 7+i, 10, 0)) {
			t.Fatalf("event %d: %+v", i, f)
		}
	}
}

func TestMarketClosedTooLongIsOneFailedEvent(t *testing.T) {
	w := newWorld(t)
	w.create(w.customer(w.tn, "9876500001"), "k", rupees1000, daily("10:00"))
	w.rates.set(func(r *rates) { r.open, r.reason = false, "holiday" })
	w.at(ist(2026, 12, 7, 10, 5))
	w.tick()
	w.tick()
	w.wantEvents(0, 0)
	w.at(ist(2026, 12, 7, 17, 0))
	w.tick()
	w.tick()
	w.wantEvents(0, 1)
	if got := w.failed()[0]; got.Outcome != sip.RunSkippedMarket {
		t.Fatalf("event: %+v", got)
	}
}

func TestHolidayAndPausedRunsSendNoEvent(t *testing.T) {
	w := newWorld(t)
	w.useFixedTenant()
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", rupees1000, daily("10:00"))
	w.cal["2026-12-07"] = true
	w.at(ist(2026, 12, 7, 10, 5))
	if r := w.tick(); r.Skipped != 1 {
		t.Fatalf("holiday: %+v", r)
	}
	w.at(ist(2026, 12, 8, 8, 0))
	w.tick()
	if _, err := w.svc.Pause(w.ctx(), c.Principal, s.UUID, "1.1.1.1"); err != nil {
		t.Fatal(err)
	}
	w.at(ist(2026, 12, 8, 10, 5))
	if r := w.tick(); r.Skipped != 1 {
		t.Fatalf("paused: %+v", r)
	}
	w.wantEvents(0, 0)
}

// A run and its event are one commit: when the event cannot be written the run is not closed, and the other way round.
func TestSIPEventIsSavedWithTheRunOrNotAtAll(t *testing.T) {
	for name, tc := range map[string]struct {
		eventType, outcome string
		charge             sip.ChargeStatus
	}{
		"executed": {sip.EventExecuted, sip.RunSuccess, sip.ChargeSucceeded},
		"failed":   {sip.EventFailed, sip.RunFailed, sip.ChargeFailed},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.create(w.customer(w.tn, "9876500001"), "k", rupees1000, daily("10:00"))
			w.fake.Script = func(sip.ChargeRequest, int) (sip.ChargeResult, error) {
				return sip.ChargeResult{Status: tc.charge, FailureCode: "declined"}, nil
			}
			w.at(ist(2026, 12, 7, 10, 5))
			closed := `SELECT count(*) FROM sip_runs WHERE outcome = '` + tc.outcome + `'`
			for _, trigger := range [][2]string{
				{"events", "NEW.event_type = '" + tc.eventType + "'"},
				{"sip_runs", "NEW.outcome = '" + tc.outcome + "'"},
			} {
				w.exec(`CREATE OR REPLACE FUNCTION test_fail_commit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'test: commit fails'; END $$`)
				w.exec(`CREATE CONSTRAINT TRIGGER test_fail_commit AFTER INSERT OR UPDATE ON ` + trigger[0] +
					` DEFERRABLE INITIALLY DEFERRED FOR EACH ROW WHEN (` + trigger[1] + `) EXECUTE FUNCTION test_fail_commit()`)
				w.tick()
				w.exec(`DROP TRIGGER test_fail_commit ON ` + trigger[0])
				if w.count(closed) != 0 || len(w.executed())+len(w.failed()) != 0 {
					t.Fatalf("with %s failing: the run or its event stayed", trigger[0])
				}
				w.clock.Advance(minutes(20))
			}
			w.tick()
			if w.count(closed) != 1 || len(w.executed())+len(w.failed()) != 1 {
				t.Fatalf("after the failures: %d runs closed, %d events", w.count(closed), len(w.executed())+len(w.failed()))
			}
		})
	}
}
