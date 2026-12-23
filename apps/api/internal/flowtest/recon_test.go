package flowtest

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/recon"
)

// Daily reconciliation tests. They run the real purchase flow, the real ledger and database, and the real recon
// service; only the payment gateway is the fake. Anomalies the platform itself would never create (a gateway that
// disagrees afterwards, a second credited payment) are made by changing what the fake gateway says or, for rows no
// API can write, through the owner connection.

type reconWorld struct {
	*purchaseWorld
	day recon.Day
}

// newReconWorld fixes the clock at noon IST so nothing sits near a day boundary.
func newReconWorld(t *testing.T) *reconWorld {
	t.Helper()
	w := newPurchaseWorld(t)
	noon := time.Date(2026, 12, 10, 12, 0, 0, 0, recon.IST).UTC()
	w.e.Clock.Set(noon)
	return &reconWorld{purchaseWorld: w, day: recon.DayOf(noon)}
}

// credit makes one credited purchase paid at the clock, with a payment the gateway lists, and returns the payment id.
func (w *reconWorld) credit(t *testing.T, id string) {
	t.Helper()
	p := w.open(t)
	at := w.e.Clock.Now()
	w.e.Gateway.SetPayment(gatewayCaptured(id, p.Str("order_id"), at))
	if r := w.mustWebhook(t, rzpEvent("payment.captured", payment(id, p.Str("order_id"), purchaseAmount, at))); r.Status != 200 {
		t.Fatalf("credit %s: %d %v", id, r.Status, r.Body)
	}
}

// run reconciles tenant A's day and fails the test on an error.
func (w *reconWorld) run(t *testing.T) recon.RunResult {
	t.Helper()
	r, err := w.e.Recon.RunDay(w.e.Ctx(w.e.A), w.e.A.UUID, w.day)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (w *reconWorld) findingTypes(t *testing.T, reportUUID string) map[string]bool {
	t.Helper()
	rep, err := w.e.Recon.Get(w.e.Ctx(w.e.A), reportUUID)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, f := range rep.Findings {
		out[f.Type] = true
	}
	return out
}

func (w *reconWorld) onlyFinding(t *testing.T, want string) recon.StoredFinding {
	t.Helper()
	r := w.run(t)
	rep, err := w.e.Recon.Get(w.e.Ctx(w.e.A), r.Report.UUID)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Status != recon.StatusCompleted || len(rep.Findings) != 1 || rep.Findings[0].Type != want {
		t.Fatalf("want one %s, got status %s and %+v", want, rep.Status, rep.Findings)
	}
	return rep.Findings[0]
}

func TestReconCleanDay(t *testing.T) {
	w := newReconWorld(t)
	w.credit(t, "pay_clean")
	// A failed attempt is listed by the gateway and recorded by us: not a finding.
	p := w.open(t)
	w.e.Gateway.SetPayment(gateway.Payment{ID: "pay_bad", OrderID: p.Str("order_id"), State: gateway.PaymentFailed, AmountPaise: purchaseAmount, PaidAt: w.e.Clock.Now()})
	w.mustWebhook(t, rzpEvent("payment.failed", payment("pay_bad", p.Str("order_id"), purchaseAmount, w.e.Clock.Now())))

	r := w.run(t)
	if !r.Wrote || r.Report.Version != 1 || r.Report.Status != recon.StatusCompleted || r.Findings != 0 {
		t.Fatalf("%+v", r)
	}
	rep, err := w.e.Recon.Get(w.e.Ctx(w.e.A), r.Report.UUID)
	if err != nil {
		t.Fatal(err)
	}
	if rep.GatewayCheck != recon.GatewayChecked || rep.VendorCheck != recon.VendorNotAvailable || rep.Provider != "razorpay" || !rep.IsCurrent ||
		rep.BusinessDate != "2026-12-10" || rep.Summary.GatewayPayments != 2 || rep.Summary.RecordedPayments != 2 || rep.Summary.LedgerCredits != 1 ||
		rep.Summary.GatewayCapturedPaise != purchaseAmount || rep.Summary.LedgerCreditedPaise != purchaseAmount || rep.Summary.GoldMg != 1000 {
		t.Fatalf("%+v", rep)
	}
	from, to := w.day.Bounds()
	if !rep.WindowStart.Equal(from) || !rep.WindowEnd.Equal(to) {
		t.Fatalf("window %v %v, want %v %v", rep.WindowStart, rep.WindowEnd, from, to)
	}
}

func TestReconFindsEachMismatch(t *testing.T) {
	t.Run("captured_unrecorded", func(t *testing.T) {
		w := newReconWorld(t)
		w.e.Gateway.SetPayment(gatewayCaptured("pay_ghost", "order_x", w.e.Clock.Now()))
		f := w.onlyFinding(t, recon.CapturedUnrecorded)
		if f.ProviderPaymentID != "pay_ghost" || f.Severity != recon.SevHigh || *f.ExpectedPaise != purchaseAmount || f.PurchaseUUID != "" {
			t.Fatalf("%+v", f)
		}
	})
	t.Run("missing_credit", func(t *testing.T) {
		w := newReconWorld(t)
		p := w.open(t)
		at := w.e.Clock.Now()
		// We recorded a failed attempt; the gateway says it was captured after all.
		w.mustWebhook(t, rzpEvent("payment.failed", payment("pay_miss", p.Str("order_id"), purchaseAmount, at)))
		w.e.Gateway.SetPayment(gatewayCaptured("pay_miss", p.Str("order_id"), at))
		f := w.onlyFinding(t, recon.MissingCredit)
		if f.Severity != recon.SevHigh || *f.ExpectedPaise != purchaseAmount || *f.ActualPaise != 0 || *f.ExpectedMg != 1000 || *f.ActualMg != 0 ||
			f.PurchaseUUID == "" || f.PaymentUUID == "" || f.Metal != "gold" {
			t.Fatalf("%+v", f)
		}
	})
	t.Run("credit_without_captured_payment", func(t *testing.T) {
		w := newReconWorld(t)
		w.credit(t, "pay_gone")
		w.e.Gateway.SetPayment(gateway.Payment{ID: "pay_gone", State: gateway.PaymentFailed, AmountPaise: purchaseAmount, PaidAt: w.e.Clock.Now()})
		f := w.onlyFinding(t, recon.CreditWithoutCapture)
		if f.Severity != recon.SevCritical || *f.ExpectedPaise != 0 || *f.ActualPaise != purchaseAmount || f.TransactionUUID == "" || *f.ActualMg != 1000 {
			t.Fatalf("%+v", f)
		}
	})
	t.Run("credit the gateway has never heard of", func(t *testing.T) {
		w := newReconWorld(t)
		w.credit(t, "pay_unknown")
		delete(w.e.Gateway.Payments, "pay_unknown") // the day's list does not hold it and a lookup says not found
		w.onlyFinding(t, recon.CreditWithoutCapture)
	})
	t.Run("amount_mismatch", func(t *testing.T) {
		w := newReconWorld(t)
		w.credit(t, "pay_amt")
		g := w.e.Gateway.Payments["pay_amt"]
		g.AmountPaise = purchaseAmount + 500
		w.e.Gateway.SetPayment(g)
		f := w.onlyFinding(t, recon.AmountMismatch)
		if *f.ExpectedPaise != purchaseAmount+500 || *f.ActualPaise != purchaseAmount {
			t.Fatalf("%+v", f)
		}
	})
	t.Run("metal_mismatch", func(t *testing.T) {
		w := newReconWorld(t)
		w.credit(t, "pay_metal")
		// The locked quantity of the purchase changed after the credit. The ledger cannot be edited; the purchase can.
		if _, err := w.e.DB.Admin.Exec(context.Background(), `UPDATE purchases SET quantity_mg = quantity_mg + 7`); err != nil {
			t.Fatal(err)
		}
		f := w.onlyFinding(t, recon.MetalMismatch)
		if *f.ExpectedMg != 1007 || *f.ActualMg != 1000 {
			t.Fatalf("%+v", f)
		}
	})
	t.Run("duplicate_credit", func(t *testing.T) {
		w := newReconWorld(t)
		w.credit(t, "pay_first")
		// A second payment recorded as credited against the same purchase, pointing at the same transaction.
		if _, err := w.e.DB.Admin.Exec(context.Background(), `
			INSERT INTO purchase_payments (tenant_id, purchase_id, provider, provider_payment_id, amount_paise, status, transaction_id, gateway_paid_at)
			SELECT tenant_id, id, provider, 'pay_second', amount_paise, 'credited', transaction_id, paid_at FROM purchases`); err != nil {
			t.Fatal(err)
		}
		w.e.Gateway.SetPayment(gatewayCaptured("pay_second", "order_x", w.e.Clock.Now()))
		r := w.run(t)
		types := w.findingTypes(t, r.Report.UUID)
		if !types[recon.DuplicateCredit] {
			t.Fatalf("no duplicate_credit: %v", types)
		}
		rep, _ := w.e.Recon.Get(w.e.Ctx(w.e.A), r.Report.UUID)
		for _, f := range rep.Findings {
			if f.Type == recon.DuplicateCredit && f.Severity != recon.SevCritical {
				t.Fatalf("severity %s", f.Severity)
			}
		}
	})
	t.Run("refunded_but_credited", func(t *testing.T) {
		w := newReconWorld(t)
		w.credit(t, "pay_ref")
		g := w.e.Gateway.Payments["pay_ref"]
		g.State, g.AmountRefundedPaise = gateway.PaymentPending, purchaseAmount
		w.e.Gateway.SetPayment(g)
		f := w.onlyFinding(t, recon.RefundedButCredited)
		if f.Severity != recon.SevCritical || *f.ExpectedPaise != 0 || *f.ActualPaise != purchaseAmount {
			t.Fatalf("%+v", f)
		}
	})
}

func TestReconNeverTouchesTheLedger(t *testing.T) {
	w := newReconWorld(t)
	w.credit(t, "pay_a")
	w.e.Gateway.SetPayment(gateway.Payment{ID: "pay_a", State: gateway.PaymentFailed, AmountPaise: purchaseAmount, PaidAt: w.e.Clock.Now()})
	before := w.e.Count(t, `SELECT count(*) FROM ledger_entries`)
	bal := w.e.BalanceMg(t, w.cust.UUID, "gold")
	if r := w.run(t); r.Findings != 1 {
		t.Fatalf("%+v", r)
	}
	if w.e.Count(t, `SELECT count(*) FROM ledger_entries`) != before || w.e.Count(t, `SELECT count(*) FROM transactions`) != 1 ||
		w.e.BalanceMg(t, w.cust.UUID, "gold") != bal || len(w.e.Gateway.RefundCalls()) != 0 {
		t.Fatal("a finding changed the ledger or moved money")
	}
}

func TestReconRerunIsIdempotentAndVersionsOnChange(t *testing.T) {
	w := newReconWorld(t)
	w.credit(t, "pay_1")
	first := w.run(t)
	if !first.Wrote || first.Report.Version != 1 {
		t.Fatalf("%+v", first)
	}
	// The same day again, many times and at once: the same report, nothing written.
	done := make(chan recon.RunResult, 6)
	for i := 0; i < 6; i++ {
		go func() {
			r, err := w.e.Recon.RunDay(w.e.Ctx(w.e.A), w.e.A.UUID, w.day)
			if err != nil {
				t.Error(err)
			}
			done <- r
		}()
	}
	for i := 0; i < 6; i++ {
		if r := <-done; r.Wrote || r.Report.UUID != first.Report.UUID || r.Report.Version != 1 {
			t.Fatalf("a repeat run wrote or changed the report: %+v", r)
		}
	}
	if n := w.e.Count(t, `SELECT count(*) FROM recon_reports`); n != 1 {
		t.Fatalf("%d reports after repeated runs", n)
	}

	// The outcome changes (a payment the gateway captured late shows up): a new version, the old one stays.
	w.e.Gateway.SetPayment(gatewayCaptured("pay_late", "order_x", w.e.Clock.Now()))
	second := w.run(t)
	if !second.Wrote || second.Report.Version != 2 || second.Report.UUID == first.Report.UUID || second.Findings != 1 {
		t.Fatalf("%+v", second)
	}
	if again := w.run(t); again.Wrote || again.Report.Version != 2 {
		t.Fatalf("repeat of version 2: %+v", again)
	}
	old, err := w.e.Recon.Get(w.e.Ctx(w.e.A), first.Report.UUID)
	if err != nil || old.IsCurrent || old.Summary.Findings != 0 || len(old.Findings) != 0 {
		t.Fatalf("version 1 was touched or is still current: %+v %v", old, err)
	}
	cur, _ := w.e.Recon.Get(w.e.Ctx(w.e.A), second.Report.UUID)
	if !cur.IsCurrent || len(cur.Findings) != 1 {
		t.Fatalf("%+v", cur)
	}
	// The list shows the current version of the day only; the versions route shows both.
	list, err := w.e.Recon.List(w.e.Ctx(w.e.A), w.day, w.day, 10)
	if err != nil || len(list) != 1 || list[0].Version != 2 {
		t.Fatalf("%+v %v", list, err)
	}
	vs, err := w.e.Recon.Versions(w.e.Ctx(w.e.A), w.day)
	if err != nil || len(vs) != 2 || vs[0].Version != 2 || !vs[0].IsCurrent || vs[1].IsCurrent {
		t.Fatalf("%+v %v", vs, err)
	}
	// Going back to the earlier outcome is a new version too: history is never rewritten.
	delete(w.e.Gateway.Payments, "pay_late")
	third := w.run(t)
	if !third.Wrote || third.Report.Version != 3 || third.Findings != 0 {
		t.Fatalf("%+v", third)
	}
}

func TestReconReportsAreAppendOnly(t *testing.T) {
	w := newReconWorld(t)
	w.e.Gateway.SetPayment(gatewayCaptured("pay_ghost", "order_x", w.e.Clock.Now()))
	w.run(t)
	for _, q := range []string{
		`UPDATE recon_reports SET status = 'failed', failure_code = 'x'`,
		`DELETE FROM recon_reports`,
		`TRUNCATE recon_reports CASCADE`,
		`UPDATE recon_findings SET severity = 'medium'`,
		`DELETE FROM recon_findings`,
		`TRUNCATE recon_findings`,
	} {
		// The owner connection is stopped by the trigger.
		if _, err := w.e.DB.Admin.Exec(context.Background(), q); err == nil || !strings.Contains(err.Error(), "append-only") {
			t.Errorf("owner: %s: %v", q, err)
		}
	}
	for _, q := range []string{`UPDATE recon_reports SET status = 'failed'`, `DELETE FROM recon_reports`, `UPDATE recon_findings SET severity = 'medium'`, `DELETE FROM recon_findings`} {
		// The application role has no privilege for them at all.
		err := w.e.DB.App.WithTenantTx(w.e.Ctx(w.e.A), func(ctx context.Context, tx pgxTx) error {
			_, err := tx.Exec(ctx, q)
			return err
		})
		if err == nil {
			t.Errorf("app role: %s was allowed", q)
		}
	}
	if w.e.Count(t, `SELECT count(*) FROM recon_reports`) != 1 || w.e.Count(t, `SELECT count(*) FROM recon_findings`) != 1 {
		t.Fatal("rows changed")
	}
}

func TestReconTenantWithoutGatewayIsSkippedExplicitly(t *testing.T) {
	w := newReconWorld(t)
	r, err := w.e.Recon.RunDay(w.e.Ctx(w.e.B), w.e.B.UUID, w.day)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := w.e.Recon.Get(w.e.Ctx(w.e.B), r.Report.UUID)
	if err != nil || rep.Status != recon.StatusSkipped || rep.GatewayCheck != recon.GatewayNone || rep.Provider != "" || rep.Summary.Findings != 0 || rep.FailureCode != "" {
		t.Fatalf("%+v %v", rep, err)
	}
	if len(w.e.Gateway.ListCalls()) != 0 {
		t.Fatal("a tenant without a gateway was sent to a gateway")
	}
	if again, _ := w.e.Recon.RunDay(w.e.Ctx(w.e.B), w.e.B.UUID, w.day); again.Wrote {
		t.Fatal("a repeat of a skipped day wrote a report")
	}
	// A revoked credential is the same as none.
	if _, err := w.e.ProviderConfigs.Revoke(w.e.Ctx(w.e.A), configActor, "payment"); err != nil {
		t.Fatal(err)
	}
	if r, err := w.e.Recon.RunDay(w.e.Ctx(w.e.A), w.e.A.UUID, w.day); err != nil || r.Report.Status != recon.StatusSkipped {
		t.Fatalf("%+v %v", r, err)
	}
}

func TestReconGatewayFailureIsAVisibleFailedReportAndAlert(t *testing.T) {
	w := newReconWorld(t)
	w.credit(t, "pay_1")
	secretError := errors.New("dial tcp 10.1.2.3:443: connection refused secret-detail-xyz")
	w.e.Gateway.SetListErr(fmt.Errorf("%w: %v", gateway.ErrUnavailable, secretError))
	r := w.run(t)
	rep, err := w.e.Recon.Get(w.e.Ctx(w.e.A), r.Report.UUID)
	if err != nil || rep.Status != recon.StatusFailed || rep.GatewayCheck != recon.GatewayFailed || rep.FailureCode != recon.FailGatewayUnavailable || len(rep.Findings) != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	log := w.e.ReconLog.String()
	if !strings.Contains(log, "ALERT reconciliation run failed") || !strings.Contains(log, recon.FailGatewayUnavailable) || strings.Contains(log, "secret-detail-xyz") ||
		strings.Contains(log, "10.1.2.3") {
		t.Fatalf("alert missing, or it carries gateway text:\n%s", log)
	}
	// The same failure again is the same report, and still alerts.
	w.e.ReconLog.Reset()
	if again := w.run(t); again.Wrote || !strings.Contains(w.e.ReconLog.String(), "ALERT reconciliation run failed") {
		t.Fatalf("%+v\n%s", again, w.e.ReconLog.String())
	}
	// A refusal is a different code, so a new version.
	w.e.Gateway.SetListErr(gateway.ErrRejected)
	if rej := w.run(t); !rej.Wrote || rej.Report.Version != 2 {
		t.Fatalf("%+v", rej)
	}
	// The gateway recovers: the next run is a completed version.
	w.e.Gateway.SetListErr(nil)
	ok := w.run(t)
	if !ok.Wrote || ok.Report.Version != 3 || ok.Report.Status != recon.StatusCompleted {
		t.Fatalf("%+v", ok)
	}
}

func TestReconLookupErrorFailsTheRun(t *testing.T) {
	w := newReconWorld(t)
	w.credit(t, "pay_1")
	// Credited by us but missing from the day's list (the gateway times it on another day): the run asks for it by id.
	// A gateway that cannot answer fails the run visibly. It never reads as "no payment".
	g := w.e.Gateway.Payments["pay_1"]
	g.PaidAt = g.PaidAt.Add(-48 * time.Hour)
	w.e.Gateway.SetPayment(g)
	w.e.Gateway.SetFetchErr(gateway.ErrUnavailable)
	r := w.run(t)
	rep, _ := w.e.Recon.Get(w.e.Ctx(w.e.A), r.Report.UUID)
	if rep.Status != recon.StatusFailed || rep.FailureCode != recon.FailGatewayUnavailable || len(rep.Findings) != 0 {
		t.Fatalf("%+v", rep)
	}
	w.e.Gateway.SetFetchErr(nil)
	if ok := w.run(t); ok.Report.Status != recon.StatusCompleted || ok.Findings != 0 {
		t.Fatalf("%+v", ok)
	}
}

func TestReconPaymentListedOnAnotherDayIsFoundByLookup(t *testing.T) {
	w := newReconWorld(t)
	w.credit(t, "pay_1")
	// Our rows say today. The gateway's own time for the payment is yesterday (so the day's list lacks it), but it
	// answers a lookup by id with a captured payment: nothing is wrong.
	g := w.e.Gateway.Payments["pay_1"]
	g.PaidAt = g.PaidAt.Add(-30 * time.Hour)
	w.e.Gateway.SetPayment(g)
	r := w.run(t)
	if r.Findings != 0 || r.Report.Status != recon.StatusCompleted {
		t.Fatalf("%+v", r)
	}
}

func TestReconTooManyUnlistedPaymentsFailsLoudly(t *testing.T) {
	w := newReconWorld(t)
	w.e.Recon.MaxLookups = 1
	w.credit(t, "pay_1")
	w.credit(t, "pay_2")
	for _, id := range []string{"pay_1", "pay_2"} {
		g := w.e.Gateway.Payments[id]
		g.PaidAt = g.PaidAt.Add(-30 * time.Hour)
		w.e.Gateway.SetPayment(g)
	}
	r := w.run(t)
	if r.Report.Status != recon.StatusFailed {
		t.Fatalf("%+v", r)
	}
	rep, _ := w.e.Recon.Get(w.e.Ctx(w.e.A), r.Report.UUID)
	if rep.FailureCode != recon.FailTooManyUnlisted {
		t.Fatalf("%+v", rep)
	}
}

func TestReconDayBoundaryIsIndiaMidnight(t *testing.T) {
	w := newReconWorld(t)
	d2 := w.day.AddDays(1)
	midnight := d2.Time() // 00:00 IST of the next day
	// Two purchases opened just before midnight IST; the gateway times them one second apart across the boundary.
	w.e.Clock.Set(midnight.Add(-30 * time.Second))
	p1, p2 := w.open(t), w.open(t)
	before, after := midnight.Add(-time.Second).UTC(), midnight.UTC()
	w.e.Clock.Set(midnight.Add(10 * time.Second))
	w.e.Gateway.SetPayment(gatewayCaptured("pay_before", p1.Str("order_id"), before))
	w.e.Gateway.SetPayment(gatewayCaptured("pay_after", p2.Str("order_id"), after))
	w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_before", p1.Str("order_id"), purchaseAmount, before)))
	w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_after", p2.Str("order_id"), purchaseAmount, after)))

	for _, c := range []struct {
		day  recon.Day
		want string
	}{{w.day, "pay_before"}, {d2, "pay_after"}} {
		r, err := w.e.Recon.RunDay(w.e.Ctx(w.e.A), w.e.A.UUID, c.day)
		if err != nil {
			t.Fatal(err)
		}
		rep, _ := w.e.Recon.Get(w.e.Ctx(w.e.A), r.Report.UUID)
		if rep.Status != recon.StatusCompleted || rep.Summary.Findings != 0 || rep.Summary.GatewayPayments != 1 || rep.Summary.RecordedPayments != 1 ||
			rep.Summary.GatewayCapturedPaise != purchaseAmount {
			t.Fatalf("%s: %+v", c.want, rep)
		}
	}
	calls := w.e.Gateway.ListCalls()
	if len(calls) != 2 || !calls[0][0].Equal(w.day.Time().UTC()) || !calls[0][1].Equal(midnight.UTC()) || !calls[1][0].Equal(midnight.UTC()) {
		t.Fatalf("list ranges %v", calls)
	}
}

func TestReconTickUsesTheClockAndTheSettleDelay(t *testing.T) {
	w := newReconWorld(t)
	w.credit(t, "pay_1") // paid at noon IST on day D
	d := w.day
	next := d.AddDays(1)

	// 23:59:59 IST on D: D is not over. Nothing for D yet.
	w.e.Clock.Set(next.Time().Add(-time.Second))
	if _, err := w.e.Recon.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := w.e.Count(t, `SELECT count(*) FROM recon_reports WHERE business_date = $1::date`, d.String()); n != 0 {
		t.Fatalf("%d reports for a day that has not ended", n)
	}
	// 01:59:59 IST on D+1: the day is over but inside the 2 hour settle delay.
	w.e.Clock.Set(next.Time().Add(2*time.Hour - time.Second))
	if _, err := w.e.Recon.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := w.e.Count(t, `SELECT count(*) FROM recon_reports WHERE business_date = $1::date`, d.String()); n != 0 {
		t.Fatalf("%d reports inside the settle delay", n)
	}
	// 02:00 IST: D is reconciled for tenant A (completed) and tenant B (no gateway). The earlier ticks already did the
	// older days of the lookback window, so this one does D only.
	w.e.Clock.Set(next.Time().Add(2 * time.Hour))
	res, err := w.e.Recon.Tick(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if res.Tenants != 2 || res.Ran != 2 || res.Wrote != 2 || res.Skipped != 1 || res.Failed != 0 {
		t.Fatalf("%+v", res)
	}
	var status, tenantA string
	if err := w.e.DB.Admin.QueryRow(context.Background(), `SELECT status, finding_count::text FROM recon_reports WHERE tenant_id = $1 AND business_date = $2::date`, w.e.A.ID, d.String()).Scan(&status, &tenantA); err != nil ||
		status != recon.StatusCompleted || tenantA != "0" {
		t.Fatalf("%s %s %v", status, tenantA, err)
	}
	if n := w.e.Count(t, `SELECT count(*) FROM recon_reports WHERE tenant_id = $1 AND business_date = $2::date AND gateway_payments = 1 AND ledger_credits = 1`, w.e.A.ID, d.String()); n != 1 {
		t.Fatalf("the day's report does not hold the payment: %d", n)
	}
	// Another tick finds nothing to do.
	if res, err := w.e.Recon.Tick(context.Background()); err != nil || res.Ran != 0 || res.Wrote != 0 {
		t.Fatalf("%+v %v", res, err)
	}
	// A failed day is tried again by the next tick, and the retry is a new version.
	w.e.Clock.Set(next.AddDays(1).Time().Add(2 * time.Hour))
	w.e.Gateway.SetListErr(gateway.ErrUnavailable)
	if res, err := w.e.Recon.Tick(context.Background()); err != nil || res.Failed != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	w.e.Gateway.SetListErr(nil)
	if res, err := w.e.Recon.Tick(context.Background()); err != nil || res.Failed != 0 || res.Wrote != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if n := w.e.Count(t, `SELECT count(*) FROM recon_reports WHERE tenant_id = $1 AND business_date = $2::date`, w.e.A.ID, next.String()); n != 2 {
		t.Fatalf("%d versions of the retried day, want failed then completed", n)
	}
}

func TestReconTenantsNeverSeeEachOthersReports(t *testing.T) {
	w := newReconWorld(t)
	w.e.Gateway.SetPayment(gatewayCaptured("pay_ghost", "order_x", w.e.Clock.Now()))
	a := w.run(t)
	owner := w.e.Staff(t, w.e.A, "owner@a.test", "owner")
	ownerB := w.e.Staff(t, w.e.B, "owner@b.test", "owner")

	got := w.e.Call(t, owner, "GET", "/v1/admin/reconciliation/reports/"+a.Report.UUID, "", nil)
	if got.Status != 200 || got.Str("uuid") != a.Report.UUID {
		t.Fatalf("%d %v", got.Status, got.Body)
	}
	if fs, _ := got.Body["findings"].([]any); len(fs) != 1 {
		t.Fatalf("%v", got.Body)
	}
	// Tenant B asks for it by uuid: not found, the same as a uuid that does not exist.
	if r := w.e.Call(t, ownerB, "GET", "/v1/admin/reconciliation/reports/"+a.Report.UUID, "", nil); r.Status != 404 {
		t.Fatalf("tenant B read tenant A's report: %d %v", r.Status, r.Body)
	}
	if r := w.e.Call(t, ownerB, "GET", "/v1/admin/reconciliation/reports/00000000-0000-4000-8000-000000000000", "", nil); r.Status != 404 {
		t.Fatalf("%d", r.Status)
	}
	for _, path := range []string{"/v1/admin/reconciliation/reports?from=2000-01-01&to=2100-01-01", "/v1/admin/reconciliation/days/" + w.day.String() + "/versions"} {
		r := w.e.Call(t, ownerB, "GET", path, "", nil)
		if items, _ := r.Body["items"].([]any); r.Status != 200 || len(items) != 0 {
			t.Fatalf("tenant B list %s: %d %v", path, r.Status, r.Body)
		}
	}
	// Underneath the routes: row level security alone hides the rows, even for a query with no tenant filter.
	if err := w.e.DB.App.WithTenantTx(db.WithTenantID(context.Background(), w.e.B.ID), func(ctx context.Context, tx pgxTx) error {
		var n int
		if err := tx.QueryRow(ctx, `SELECT (SELECT count(*) FROM recon_reports) + (SELECT count(*) FROM recon_findings)`).Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Errorf("tenant B sees %d rows of tenant A", n)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	// Tenant B cannot write a row for tenant A either.
	err := w.e.DB.App.WithTenantTx(db.WithTenantID(context.Background(), w.e.B.ID), func(ctx context.Context, tx pgxTx) error {
		_, err := tx.Exec(ctx, `INSERT INTO recon_reports (tenant_id, business_date, version, status, gateway_check, vendor_check, window_start, window_end, fingerprint, generated_at)
			VALUES ($1, '2026-01-01', 1, 'skipped', 'no_gateway', 'not_available', now(), now() + interval '1 day', repeat('a', 64), now())`, w.e.A.ID)
		return err
	})
	if err == nil {
		t.Fatal("tenant B wrote a report for tenant A")
	}
}

func TestReconRoutesAreReadOnlyAndRoleGated(t *testing.T) {
	w := newReconWorld(t)
	w.run(t)
	owner := w.e.Staff(t, w.e.A, "owner@a.test", "owner")
	acct := w.e.Staff(t, w.e.A, "acct@a.test", "accountant")
	counterStaff := w.e.Staff(t, w.e.A, "counter@a.test", "counter_staff")
	list := "/v1/admin/reconciliation/reports"
	for name, s := range map[string]Session{"owner": owner, "accountant": acct} {
		if r := w.e.Call(t, s, "GET", list, "", nil); r.Status != 200 {
			t.Errorf("%s: %d", name, r.Status)
		}
	}
	if r := w.e.Call(t, counterStaff, "GET", list, "", nil); r.Status != 403 {
		t.Errorf("counter staff: %d", r.Status)
	}
	if r := w.e.Call(t, w.cust, "GET", list, "", nil); r.Status != 403 {
		t.Errorf("customer: %d", r.Status)
	}
	if r := w.e.CallTenant(t, w.e.A, "", "GET", list, "", nil); r.Status != 401 {
		t.Errorf("anonymous: %d", r.Status)
	}
	// Nothing writes: every other method on these paths is refused.
	for _, m := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		for _, p := range []string{list, list + "/" + w.day.String(), "/v1/admin/reconciliation/days/" + w.day.String() + "/versions"} {
			if r := w.e.Call(t, owner, m, p, Key("x"), map[string]any{}); r.Status != 404 && r.Status != 405 {
				t.Errorf("%s %s answered %d", m, p, r.Status)
			}
		}
	}
	for _, c := range []struct{ path string }{{list + "?from=nope"}, {list + "?to=2026-02-30"}, {list + "?limit=0"}, {list + "?limit=101"}, {"/v1/admin/reconciliation/days/nope/versions"}} {
		if r := w.e.Call(t, owner, "GET", c.path, "", nil); r.Status != 400 {
			t.Errorf("%s: %d", c.path, r.Status)
		}
	}
	if r := w.e.Call(t, owner, "GET", list+"/not-a-uuid", "", nil); r.Status != 404 {
		t.Errorf("bad uuid: %d", r.Status)
	}
}

func TestReconStoresAndLogsNoPayloadOrPersonalData(t *testing.T) {
	w := newReconWorld(t)
	w.credit(t, "pay_pii")
	// The gateway's payment carries a reason text; none of it may reach a report.
	g := w.e.Gateway.Payments["pay_pii"]
	g.FailureReason = "customer Asha Verma card 4111111111111111 declined"
	g.State = gateway.PaymentFailed
	w.e.Gateway.SetPayment(g)
	w.e.Gateway.SetPayment(gatewayCaptured("pay_other", "order_x", w.e.Clock.Now()))
	r := w.run(t)
	if r.Findings != 2 {
		t.Fatalf("%+v", r)
	}
	owner := w.e.Staff(t, w.e.A, "owner@a.test", "owner")
	api := w.e.Call(t, owner, "GET", "/v1/admin/reconciliation/reports/"+r.Report.UUID, "", nil)
	if api.Status != 200 {
		t.Fatal(api.Status)
	}
	// Everything the module stored, and everything it logged, as one blob.
	var dump strings.Builder
	for _, table := range []string{"recon_reports", "recon_findings"} {
		var s string
		if err := w.e.DB.Admin.QueryRow(context.Background(), fmt.Sprintf(`SELECT coalesce(string_agg(to_jsonb(t)::text, ' '), '') FROM %s t`, table)).Scan(&s); err != nil {
			t.Fatal(err)
		}
		dump.WriteString(s)
	}
	dump.WriteString(fmt.Sprint(api.Body))
	dump.WriteString(w.e.ReconLog.String())
	got := dump.String()
	for _, secret := range []string{w.creds.KeyID, w.creds.KeySecret, w.creds.WebhookSecret, "Asha", "Verma", "4111", "declined", "9876540001", "rzp_test", "whsecret", "keysecret", w.cust.Token} {
		if strings.Contains(got, secret) {
			t.Errorf("a report or a log line holds %q", secret)
		}
	}
	// The columns that exist hold ids, amounts and codes only.
	rows, err := w.e.DB.Admin.Query(context.Background(), `SELECT table_name, column_name FROM information_schema.columns
		WHERE table_name IN ('recon_reports', 'recon_findings') AND (column_name ~ '(payload|raw|body|phone|email|name|secret|token|card|key)')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var tbl, col string
		_ = rows.Scan(&tbl, &col)
		t.Errorf("%s.%s looks like it could hold a payload or personal data", tbl, col)
	}
}

func TestReconVendorSideSaysNotAvailable(t *testing.T) {
	w := newReconWorld(t)
	w.credit(t, "pay_1")
	r := w.run(t)
	rep, _ := w.e.Recon.Get(w.e.Ctx(w.e.A), r.Report.UUID)
	if rep.VendorCheck != recon.VendorNotAvailable {
		t.Fatalf("%+v", rep)
	}
	// The sale is queued for the vendor. Sending it is the vendor.orders job's work: reconciliation leaves it alone.
	if n := w.e.Count(t, `SELECT count(*) FROM vendor_orders WHERE status = 'pending' AND attempts = 0`); n != 1 {
		t.Fatalf("%d untouched vendor orders, want 1", n)
	}
}
