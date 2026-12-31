package flowtest

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/recon"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// Reconciliation of reversed sales: real sales and purchases, real reversing entries.

// reverseAll reverses every credit entry of the tenant that is not reversed yet, at the clock.
func (e *Env) reverseAll(t *testing.T, tn testutil.Tenant) {
	t.Helper()
	rows, err := e.DB.Admin.Query(context.Background(), `SELECT l.uuid::text FROM ledger_entries l
		WHERE l.tenant_id = $1 AND l.reverses_entry_id IS NULL
		  AND NOT EXISTS (SELECT 1 FROM ledger_entries r WHERE r.reverses_entry_id = l.id)`, tn.ID)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil || len(ids) == 0 {
		t.Fatalf("nothing to reverse: %v", err)
	}
	err = e.DB.App.WithTenantTx(e.Ctx(tn), func(ctx context.Context, tx pgx.Tx) error {
		for _, id := range ids {
			if _, err := ledger.Reverse(ctx, tx, id, e.Clock.Now()); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// reportOf reconciles one day of tenant A and reads the report back.
func (e *Env) reportOf(t *testing.T, day recon.Day) (recon.RunResult, recon.Report) {
	t.Helper()
	r, err := e.Recon.RunDay(e.Ctx(e.A), e.A.UUID, day)
	if err != nil {
		t.Fatal(err)
	}
	rep, err := e.Recon.Get(e.Ctx(e.A), r.Report.UUID)
	if err != nil {
		t.Fatal(err)
	}
	return r, rep
}

func TestReconVendorReversedSale(t *testing.T) {
	w := newVendorReconWorld(t)
	qty := w.sell(t)
	sale := w.saleUUID(t)
	w.tick(t)
	if _, rep := w.recon(t, w.e.A); len(rep.Findings) != 0 {
		t.Fatalf("%+v", rep.Findings)
	}
	w.e.reverseAll(t, w.e.A)
	before := w.orderRows(t)
	next, rep := w.recon(t, w.e.A)
	wantVendorFinding(t, rep, recon.VendorOrderReversedSale, recon.SevHigh, sale, 0, qty)
	if again, _ := w.recon(t, w.e.A); !next.Wrote || again.Wrote || w.orderRows(t) != before {
		t.Fatalf("%+v %+v", next, again)
	}
}

func TestReconVendorReversedBeforeTheOrderIsBought(t *testing.T) {
	w := newVendorReconWorld(t)
	qty := w.sell(t)
	w.e.reverseAll(t, w.e.A)
	// Not "pending": nothing was sold. But the vendor will still be asked for the metal.
	_, rep := w.recon(t, w.e.A)
	wantVendorFinding(t, rep, recon.VendorOrderReversedSale, recon.SevHigh, w.saleUUID(t), 0, qty)

	// An order the vendor refused buys nothing for a sale that no longer exists.
	w.admin(t, `UPDATE vendor_orders SET status = 'failed'`)
	if _, rep = w.recon(t, w.e.A); len(rep.Findings) != 0 {
		t.Fatalf("%+v", rep.Findings)
	}
}

func TestReconVendorReversalOnALaterDay(t *testing.T) {
	w := newVendorReconWorld(t)
	qty := w.sell(t)
	sale := w.saleUUID(t)
	w.tick(t)
	day := recon.DayOf(w.e.Clock.Now())
	first, rep := w.e.reportOf(t, day)
	if len(rep.Findings) != 0 {
		t.Fatalf("%+v", rep.Findings)
	}

	w.e.Clock.Set(w.e.Clock.Now().Add(24 * time.Hour))
	w.e.reverseAll(t, w.e.A)
	// The reversal is reported on its own day, and the day of the sale does not change.
	_, rep = w.e.reportOf(t, day.AddDays(1))
	wantVendorFinding(t, rep, recon.VendorOrderReversedSale, recon.SevHigh, sale, 0, qty)
	if again, _ := w.e.reportOf(t, day); again.Wrote || again.Report.UUID != first.Report.UUID {
		t.Fatalf("the day of the sale changed: %+v", again)
	}
	if _, rep = w.e.reportOf(t, day.AddDays(2)); len(rep.Findings) != 0 {
		t.Fatalf("reported twice: %+v", rep.Findings)
	}
	// Another shop sees nothing of it.
	if _, repB := w.recon(t, w.e.B); len(repB.Findings) != 0 {
		t.Fatalf("%+v", repB.Findings)
	}
}

func TestReconReversedPurchase(t *testing.T) {
	t.Run("money kept", func(t *testing.T) {
		w := newReconWorld(t)
		w.credit(t, "pay_rev")
		w.e.reverseAll(t, w.e.A)
		f := w.onlyFinding(t, recon.MissingCredit)
		if f.Severity != recon.SevHigh || *f.ExpectedPaise != purchaseAmount || *f.ActualPaise != 0 || *f.ExpectedMg != 1000 || *f.ActualMg != 0 || f.TransactionUUID == "" {
			t.Fatalf("%+v", f)
		}
		_, rep := w.e.reportOf(t, w.day)
		if rep.Summary.LedgerCredits != 0 || rep.Summary.LedgerCreditedPaise != 0 || rep.Summary.GoldMg != 0 {
			t.Fatalf("%+v", rep.Summary)
		}
		if again := w.run(t); again.Wrote {
			t.Fatalf("%+v", again)
		}
	})
	t.Run("money returned", func(t *testing.T) {
		w := newReconWorld(t)
		w.credit(t, "pay_back")
		g := w.e.Gateway.Payments["pay_back"]
		g.State, g.AmountRefundedPaise = gateway.PaymentPending, purchaseAmount
		w.e.Gateway.SetPayment(g)
		w.e.reverseAll(t, w.e.A)
		if r := w.run(t); r.Findings != 0 {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("money never there", func(t *testing.T) {
		w := newReconWorld(t)
		w.credit(t, "pay_no")
		w.e.Gateway.SetPayment(gateway.Payment{ID: "pay_no", State: gateway.PaymentFailed, AmountPaise: purchaseAmount, PaidAt: w.e.Clock.Now()})
		w.onlyFinding(t, recon.CreditWithoutCapture)
		w.e.reverseAll(t, w.e.A)
		if r := w.run(t); !r.Wrote || r.Findings != 0 {
			t.Fatalf("%+v", r)
		}
	})
	t.Run("refunded and reversed the next day, the first day run again", func(t *testing.T) {
		w := newReconWorld(t)
		w.credit(t, "pay_fix")
		w.run(t)
		w.e.Clock.Set(w.e.Clock.Now().Add(24 * time.Hour))
		g := w.e.Gateway.Payments["pay_fix"]
		g.State, g.AmountRefundedPaise = gateway.PaymentPending, purchaseAmount
		w.e.Gateway.SetPayment(g)
		w.e.reverseAll(t, w.e.A)
		// The refund and the reversal are read together: a corrected payment raises no alert on either day.
		for _, d := range []recon.Day{w.day, w.day.AddDays(1)} {
			if _, rep := w.e.reportOf(t, d); len(rep.Findings) != 0 {
				t.Fatalf("%s: %+v", d, rep.Findings)
			}
		}
	})
	t.Run("reversed on a later day", func(t *testing.T) {
		w := newReconWorld(t)
		w.credit(t, "pay_late")
		if r := w.run(t); r.Findings != 0 {
			t.Fatalf("%+v", r)
		}
		w.e.Clock.Set(w.e.Clock.Now().Add(24 * time.Hour))
		w.e.reverseAll(t, w.e.A)
		_, rep := w.e.reportOf(t, w.day.AddDays(1))
		if len(rep.Findings) != 1 || rep.Findings[0].Type != recon.MissingCredit || rep.Findings[0].ProviderPaymentID != "pay_late" {
			t.Fatalf("%+v", rep.Findings)
		}
		if _, rep = w.e.reportOf(t, w.day.AddDays(2)); len(rep.Findings) != 0 {
			t.Fatalf("reported twice: %+v", rep.Findings)
		}
	})
}
