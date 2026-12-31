package flowtest

import (
	"context"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// setPaidShopStatus changes the status of a shop and rebuilds the app, so no cached status is used.
func setPaidShopStatus(t *testing.T, e *Env, tn testutil.Tenant, status string) {
	t.Helper()
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE tenants SET status = $2::text::tenant_status_t WHERE id = $1`, tn.ID, status); err != nil {
		t.Fatal(err)
	}
	d := e.Deps
	d.Resolver = &tenancy.Resolver{Store: tenancy.PGStore{Pool: e.DB.App}}
	app, err := server.New(d)
	if err != nil {
		t.Fatal(err)
	}
	e.App = app
}

// The customer paid. What happened to the shop since then must not lose the payment.
func TestPaymentWebhookIsTakenForEveryShopStatus(t *testing.T) {
	for _, status := range []string{"lapsed", "suspended"} {
		t.Run(status, func(t *testing.T) {
			w := newPurchaseWorld(t)
			p := w.open(t)
			setPaidShopStatus(t, w.e, w.e.A, status)
			body := rzpEvent("payment.captured", payment("pay_late", p.Str("order_id"), purchaseAmount, w.e.Clock.Now()))
			for i := 0; i < 2; i++ { // the gateway repeats its messages
				if r := w.mustWebhook(t, body); r.Status != 200 {
					t.Fatalf("webhook: %d %v", r.Status, r.Body)
				}
			}
			if n := w.e.Count(t, `SELECT count(*) FROM purchase_payments WHERE provider_payment_id = 'pay_late'`); n != 1 {
				t.Fatalf("%d payment rows, want 1", n)
			}
			if n := w.ledgerEntries(t); n != 1 {
				t.Fatalf("%d ledger entries, want 1", n)
			}
			// The signature is still checked.
			if r, err := w.webhook(w.e.A, "wrong secret", body); err != nil || r.Status < 400 {
				t.Fatalf("a bad signature was taken: %d %v", r.Status, err)
			}
		})
	}
}

// The gateway accepts a refund and reports later that it failed. The customer must not be told the money is back.
func TestRefundThatFailsAfterItWasAcceptedIsMarkedFailed(t *testing.T) {
	w := newPurchaseWorld(t)
	p := w.open(t)
	w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_f", p.Str("order_id"), purchaseAmount-1, w.e.Clock.Now())))
	w.e.Events.Settle(t)
	if s := w.state(t, p.Str("uuid")).Str("state"); s != "refunded" {
		t.Fatalf("state after the worker: %s", s)
	}
	var refund string
	if err := w.e.DB.Admin.QueryRow(context.Background(), `SELECT provider_refund_id FROM purchase_payments WHERE provider_payment_id = 'pay_f'`).Scan(&refund); err != nil {
		t.Fatal(err)
	}
	// A message about another refund changes nothing.
	w.mustWebhook(t, rzpRefundEvent("refund.failed", "rfnd_other", "pay_f", purchaseAmount-1))
	if s := w.state(t, p.Str("uuid")).Str("state"); s != "refunded" {
		t.Fatalf("another refund's message moved the state to %s", s)
	}
	for i := 0; i < 2; i++ {
		if r := w.mustWebhook(t, rzpRefundEvent("refund.failed", refund, "pay_f", purchaseAmount-1)); r.Status != 200 {
			t.Fatalf("webhook: %d %v", r.Status, r.Body)
		}
	}
	if s := w.state(t, p.Str("uuid")).Str("state"); s != "refund_failed" {
		t.Errorf("state %s, want refund_failed", s)
	}
	if n := w.e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'purchase_refund_failed'`); n != 1 {
		t.Errorf("%d audit rows, want 1", n)
	}
}

func TestStaffSeeAndRetryAFailedRefund(t *testing.T) {
	w := newPurchaseWorld(t)
	e := w.e
	owner, counter, ownerB := e.Staff(t, e.A, "o@a.test", "owner"), e.Staff(t, e.A, "c@a.test", "counter_staff"), e.Staff(t, e.B, "o@b.test", "owner")
	p := w.open(t)
	e.Gateway.SetRefundErr(gateway.ErrRejected)
	w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_x", p.Str("order_id"), purchaseAmount-1, e.Clock.Now())))
	e.Events.Settle(t)

	list := func(s Session) []any {
		r := e.Call(t, s, "GET", "/v1/admin/purchases?state=refund_failed", "", nil)
		if r.Status != 200 {
			t.Fatalf("list: %d %v", r.Status, r.Body)
		}
		return invItems(r)
	}
	items := list(owner)
	if len(items) != 1 || items[0].(map[string]any)["uuid"] != p.Str("uuid") {
		t.Fatalf("the failed refund is not listed: %v", items)
	}
	if n := len(list(ownerB)); n != 0 {
		t.Errorf("another shop sees %d", n)
	}
	path := "/v1/admin/purchases/" + p.Str("uuid") + "/retry-refund"
	if r := e.Call(t, counter, "POST", path, Key("r"), nil); r.Status != 403 {
		t.Errorf("counter staff retried a refund: %d", r.Status)
	}
	e.Gateway.SetRefundErr(nil)
	key := Key("r")
	for i := 0; i < 2; i++ {
		if r := e.Call(t, owner, "POST", path, key, nil); r.Status >= 300 {
			t.Fatalf("retry: %d %v", r.Status, r.Body)
		}
	}
	e.Events.Settle(t)
	if s := w.state(t, p.Str("uuid")).Str("state"); s != "refunded" {
		t.Errorf("state %s", s)
	}
	if n := e.Gateway.DistinctRefunds(); n != 1 {
		t.Errorf("%d refunds paid, want 1", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'purchase_refund_retried' AND actor_type = 'staff'`); n != 1 {
		t.Errorf("%d audit rows, want 1", n)
	}
}

// A refund that failed after it was accepted is retried as a new refund. Late messages about the failed one change
// nothing, before or after the retry.
func TestRefundFailedLaterIsRetriedAsANewRefund(t *testing.T) {
	w := newPurchaseWorld(t)
	e := w.e
	owner := e.Staff(t, e.A, "o@a.test", "owner")
	p := w.open(t)
	w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_r", p.Str("order_id"), purchaseAmount-1, e.Clock.Now())))
	e.Events.Settle(t)
	var first string
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT provider_refund_id FROM purchase_payments WHERE provider_payment_id = 'pay_r'`).Scan(&first); err != nil {
		t.Fatal(err)
	}
	send := func(event string) {
		t.Helper()
		if r := w.mustWebhook(t, rzpRefundEvent(event, first, "pay_r", purchaseAmount-1)); r.Status != 200 {
			t.Fatalf("%s: %d %v", event, r.Status, r.Body)
		}
	}
	want := func(state string) {
		t.Helper()
		if s := w.state(t, p.Str("uuid")).Str("state"); s != state {
			t.Fatalf("state %s, want %s", s, state)
		}
	}
	send("refund.failed")
	send("refund.processed")
	want("refund_failed")

	if r := e.Call(t, owner, "POST", "/v1/admin/purchases/"+p.Str("uuid")+"/retry-refund", Key("r"), nil); r.Status != 200 {
		t.Fatalf("retry: %d %v", r.Status, r.Body)
	}
	send("refund.failed")
	send("refund.processed")
	want("refund_pending")
	e.Events.Settle(t)
	want("refunded")
	send("refund.failed")
	want("refunded")
	if n := e.Gateway.DistinctRefunds(); n != 2 {
		t.Errorf("%d refunds asked of the gateway, want the failed one and its retry", n)
	}
}

// The same retry sent again is the same retry: it asks the gateway nothing, even after the refund it started failed.
func TestRefundRetryKeyIsUsedOnce(t *testing.T) {
	w := newPurchaseWorld(t)
	e := w.e
	owner := e.Staff(t, e.A, "o@a.test", "owner")
	p := w.open(t)
	e.Gateway.SetRefundErr(gateway.ErrRejected)
	w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_k", p.Str("order_id"), purchaseAmount-1, e.Clock.Now())))
	e.Events.Settle(t)
	path := "/v1/admin/purchases/" + p.Str("uuid") + "/retry-refund"
	retry := func(key string) {
		t.Helper()
		if r := e.Call(t, owner, "POST", path, key, nil); r.Status != 200 {
			t.Fatalf("retry: %d %v", r.Status, r.Body)
		}
		e.Events.Settle(t)
	}
	key := Key("r")
	retry(key) // refused again
	asked := len(e.Gateway.RefundCalls())
	e.Gateway.SetRefundErr(nil)
	retry(key)
	if n := len(e.Gateway.RefundCalls()); n != asked {
		t.Fatalf("a repeated retry asked the gateway again: %d calls, had %d", n, asked)
	}
	if s := w.state(t, p.Str("uuid")).Str("state"); s != "refund_failed" {
		t.Fatalf("state %s", s)
	}
	retry(Key("r")) // a new retry
	if s := w.state(t, p.Str("uuid")).Str("state"); s != "refunded" {
		t.Errorf("state after a new retry: %s", s)
	}
}
