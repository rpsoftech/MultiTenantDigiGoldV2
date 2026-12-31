package sip_test

import (
	"errors"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sip"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/telemetry"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/telemetry/otlptest"
)

// A refund of a SIP debit counts each failed try, and once when it is recorded.
func TestSIPRefundsAreCounted(t *testing.T) {
	w := newWorld(t)
	w.svc.MaxChargeAttempts = 1
	col := otlptest.Start(t)
	c := w.customer(w.tn, "9876500001")
	sp := w.create(c, "k", rupees1000, daily("10:00"))
	w.fake.Script = func(sip.ChargeRequest, int) (sip.ChargeResult, error) {
		w.clock.Advance(5 * time.Minute)
		w.rates.set(func(r *rates) { r.absent = true })
		return sip.ChargeResult{Status: sip.ChargeSucceeded}, nil
	}
	w.fake.RefundErr = errors.New("gateway down")
	w.at(ist(2026, 12, 7, 10, 5))
	w.tick() // plans the run
	w.tick() // collects, then the refund fails
	w.tick() // and fails again
	if got := w.runs(sp.UUID); got[0].Outcome != sip.RunRefunding {
		t.Fatalf("runs: %+v", got)
	}
	w.fake.RefundErr = nil
	w.tick()
	w.tick()
	col.Telemetry.Shutdown()
	done, _ := col.Value(telemetry.MetricPaymentRefunds, "outcome", telemetry.RefundDone)
	failed, _ := col.Value(telemetry.MetricPaymentRefunds, "outcome", telemetry.RefundFailed)
	if done != 1 || failed != 2 {
		t.Fatalf("done %v failed %v, want 1 and 2", done, failed)
	}
}
