package flowtest

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/recon"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/vendorbuy"
)

// Ledger against vendor orders. Real sales, the real trigger that queues the order, the real vendor job against a
// fake vendor, and the real reconciliation.

// newVendorReconWorld is a vendor world whose reconciliation compares vendor orders, as the worker's does.
func newVendorReconWorld(t *testing.T) *vendorWorld {
	t.Helper()
	w := newVendorWorld(t)
	w.configure(t, w.e.A, "key-a", w.secret)
	w.e.Recon.Vendor = recon.OrderCheck{Sales: ledger.Reader{DB: w.e.DB.App}, Quotes: pricing.Reader{DB: w.e.DB.App},
		Orders: vendorbuy.Reader{DB: w.e.DB.App}}
	return w
}

func (w *vendorWorld) recon(t *testing.T, tn testutil.Tenant) (recon.RunResult, recon.Report) {
	t.Helper()
	r, err := w.e.Recon.RunDay(w.e.Ctx(tn), tn.UUID, recon.DayOf(w.e.Clock.Now()))
	if err != nil {
		t.Fatal(err)
	}
	rep, err := w.e.Recon.Get(w.e.Ctx(tn), r.Report.UUID)
	if err != nil {
		t.Fatal(err)
	}
	return r, rep
}

func (w *vendorWorld) saleUUID(t *testing.T) string {
	t.Helper()
	var id string
	if err := w.e.DB.Admin.QueryRow(context.Background(), `SELECT uuid::text FROM transactions WHERE tenant_id = $1`, w.e.A.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (w *vendorWorld) admin(t *testing.T, sql string) {
	t.Helper()
	if _, err := w.e.DB.Admin.Exec(context.Background(), sql); err != nil {
		t.Fatal(err)
	}
}

// orderRows is every vendor order as stored, to show that reconciliation changes none.
func (w *vendorWorld) orderRows(t *testing.T) string {
	t.Helper()
	var s string
	if err := w.e.DB.Admin.QueryRow(context.Background(), `SELECT coalesce(string_agg(to_jsonb(o)::text, ' ' ORDER BY id), '') FROM vendor_orders o`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func wantVendorFinding(t *testing.T, rep recon.Report, typ, sev, sale string, expected, actual int64) {
	t.Helper()
	if rep.VendorCheck != recon.VendorChecked || len(rep.Findings) != 1 {
		t.Fatalf("want one %s, got %s %+v", typ, rep.VendorCheck, rep.Findings)
	}
	f := rep.Findings[0]
	if f.Type != typ || f.Severity != sev || f.TransactionUUID != sale || f.ProviderPaymentID != "sale:"+sale ||
		f.Provider != "vendor_platform" || f.Metal != "gold" || *f.ExpectedMg != expected || *f.ActualMg != actual {
		t.Fatalf("%+v", f)
	}
}

func TestReconVendorPendingThenBought(t *testing.T) {
	w := newVendorReconWorld(t)
	qty := w.sell(t)
	sale := w.saleUUID(t)
	before := w.orderRows(t)

	// The shop has no payment gateway: the report is skipped on that side and still checks the vendor side.
	first, rep := w.recon(t, w.e.A)
	if rep.Status != recon.StatusSkipped || rep.Summary.Findings != 1 || rep.Summary.Critical != 0 {
		t.Fatalf("%+v", rep)
	}
	wantVendorFinding(t, rep, recon.VendorOrderPending, recon.SevHigh, sale, qty, 0)
	if again, _ := w.recon(t, w.e.A); again.Wrote || again.Report.UUID != first.Report.UUID {
		t.Fatalf("a repeat run wrote: %+v", again)
	}
	if calls, _ := w.v.count(); calls != 0 || w.orderRows(t) != before {
		t.Fatal("reconciliation called the vendor or changed an order")
	}

	w.tick(t)
	next, rep := w.recon(t, w.e.A)
	if !next.Wrote || next.Report.Version != 2 || rep.VendorCheck != recon.VendorChecked || len(rep.Findings) != 0 {
		t.Fatalf("%+v %+v", next, rep)
	}
}

func TestReconVendorFailedOrder(t *testing.T) {
	w := newVendorReconWorld(t)
	qty := w.sell(t)
	w.v.set(func() { w.v.status = http.StatusUnprocessableEntity })
	w.tick(t)
	w.want(t, "failed", 1)
	_, rep := w.recon(t, w.e.A)
	wantVendorFinding(t, rep, recon.VendorOrderFailed, recon.SevHigh, w.saleUUID(t), qty, 0)

	owner := w.e.Staff(t, w.e.A, "owner@a.test", "owner")
	api := w.e.Call(t, owner, "GET", "/v1/admin/reconciliation/reports/"+rep.UUID, "", nil)
	if body := fmt.Sprint(api.Body); api.Status != 200 || !strings.Contains(body, "vendor_order_failed") ||
		!strings.Contains(body, "vendor_check:checked") || strings.Contains(body, w.secret) {
		t.Fatalf("%d %v", api.Status, api.Body)
	}
}

func TestReconVendorMissingOrderIsCritical(t *testing.T) {
	w := newVendorReconWorld(t)
	qty := w.sell(t)
	w.admin(t, `DELETE FROM vendor_orders`) // no way of selling leaves a dynamic sale without one
	_, rep := w.recon(t, w.e.A)
	wantVendorFinding(t, rep, recon.VendorOrderMissing, recon.SevCritical, w.saleUUID(t), qty, 0)
	if rep.Summary.Critical != 1 || !strings.Contains(w.e.ReconLog.String(), "ALERT reconciliation found critical mismatches") {
		t.Fatalf("%+v\n%s", rep.Summary, w.e.ReconLog.String())
	}
}

func TestReconVendorMismatchedOrder(t *testing.T) {
	w := newVendorReconWorld(t)
	qty := w.sell(t)
	w.tick(t)
	// The database refuses this change; only an owner who turns the guard off can make it.
	w.admin(t, `ALTER TABLE vendor_orders DISABLE TRIGGER vendor_orders_guard`)
	w.admin(t, `UPDATE vendor_orders SET quantity_mg = quantity_mg - 3`)
	_, rep := w.recon(t, w.e.A)
	wantVendorFinding(t, rep, recon.VendorOrderMismatch, recon.SevHigh, w.saleUUID(t), qty, qty-3)
}

func TestReconVendorIgnoresFixedPriceSalesAndOtherShops(t *testing.T) {
	w := newVendorReconWorld(t)
	w.admin(t, fmt.Sprintf(`UPDATE pricing_settings SET price_mode = 'fixed', fixed_rate_paise_g = 600000 WHERE tenant_id = %d`, w.e.A.ID))
	w.sell(t)
	_, rep := w.recon(t, w.e.A)
	if rep.VendorCheck != recon.VendorChecked || len(rep.Findings) != 0 {
		t.Fatalf("a fixed price sale needs no order: %+v", rep)
	}
	// Another shop's waiting order is not this shop's finding, and the other way round.
	staff, cust := w.e.Staff(t, w.e.B, "v@b.test", "counter_staff"), w.e.Customer(t, w.e.B, "9876530002")
	w.e.Fund(t, staff, cust, "gold", 600_000)
	if _, repB := w.recon(t, w.e.B); len(repB.Findings) != 1 || repB.Findings[0].Type != recon.VendorOrderPending {
		t.Fatalf("%+v", repB)
	}
	if again, _ := w.recon(t, w.e.A); again.Wrote || again.Findings != 0 {
		t.Fatalf("%+v", again)
	}
}

func TestReconVendorSideSurvivesAGatewayFailure(t *testing.T) {
	w := newVendorReconWorld(t)
	w.e.ConfigurePayments(t, w.e.A)
	qty := w.sell(t)
	w.e.Gateway.SetListErr(gateway.ErrUnavailable)
	_, rep := w.recon(t, w.e.A)
	if rep.Status != recon.StatusFailed || rep.GatewayCheck != recon.GatewayFailed {
		t.Fatalf("%+v", rep)
	}
	wantVendorFinding(t, rep, recon.VendorOrderPending, recon.SevHigh, w.saleUUID(t), qty, 0)
}

// duringOrders runs a function once, just before the vendor orders are read.
type duringOrders struct {
	recon.Orders
	do func()
}

func (d *duringOrders) OrdersOn(ctx context.Context, from, to time.Time) ([]vendorbuy.Order, error) {
	if d.do != nil {
		d.do()
		d.do = nil
	}
	return d.Orders.OrdersOn(ctx, from, to)
}

// A day reconciled while the shop is still selling: the new sale is left for the next run, not reported as an order
// with no sale.
func TestReconVendorSaleDuringTheRun(t *testing.T) {
	w := newVendorReconWorld(t)
	staff, cust := w.e.Staff(t, w.e.A, "late@a.test", "counter_staff"), w.e.Customer(t, w.e.A, "9876530009")
	check := w.e.Recon.Vendor.(recon.OrderCheck)
	check.Orders = &duringOrders{Orders: check.Orders, do: func() { w.e.Fund(t, staff, cust, "gold", 600_000) }}
	w.e.Recon.Vendor = check
	if _, rep := w.recon(t, w.e.A); len(rep.Findings) != 0 {
		t.Fatalf("%+v", rep.Findings)
	}
	if _, rep := w.recon(t, w.e.A); len(rep.Findings) != 1 || rep.Findings[0].Type != recon.VendorOrderPending {
		t.Fatalf("%+v", rep.Findings)
	}
}
