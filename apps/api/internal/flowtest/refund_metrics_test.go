package flowtest

import (
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/telemetry"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/telemetry/otlptest"
)

// Each refund is counted once, when it is recorded: repeats of the same report count nothing.
func TestPurchaseRefundsAreCounted(t *testing.T) {
	refunds := func(c *otlptest.Collector) (done, failed float64) {
		c.Telemetry.Shutdown()
		done, _ = c.Value(telemetry.MetricPaymentRefunds, "outcome", telemetry.RefundDone)
		failed, _ = c.Value(telemetry.MetricPaymentRefunds, "outcome", telemetry.RefundFailed)
		return done, failed
	}
	// short opens an order and reports a payment of the wrong amount, which must be refunded.
	short := func(t *testing.T, w *purchaseWorld, id string) []byte {
		p := w.open(t)
		body := rzpEvent("payment.captured", payment(id, p.Str("order_id"), purchaseAmount-1, w.e.Clock.Now()))
		w.mustWebhook(t, body)
		return body
	}
	t.Run("returned by the worker", func(t *testing.T) {
		w := newPurchaseWorld(t)
		c := otlptest.Start(t)
		body := short(t, w, "pay_m1")
		w.e.Events.Settle(t)
		w.mustWebhook(t, body)
		w.mustWebhook(t, rzpRefundEvent("refund.processed", "rfnd_again", "pay_m1", purchaseAmount-1))
		w.e.Events.Settle(t)
		if done, failed := refunds(c); done != 1 || failed != 0 {
			t.Fatalf("done %v failed %v, want 1 and 0", done, failed)
		}
	})
	t.Run("refused by the gateway, then refunded by hand", func(t *testing.T) {
		w := newPurchaseWorld(t)
		c := otlptest.Start(t)
		w.e.Gateway.SetRefundErr(gateway.ErrRejected)
		short(t, w, "pay_m2")
		w.e.Events.Settle(t)
		for range 2 {
			w.mustWebhook(t, rzpRefundEvent("refund.processed", "rfnd_hand", "pay_m2", purchaseAmount-1))
		}
		w.e.Events.Settle(t)
		if done, failed := refunds(c); done != 1 || failed != 1 {
			t.Fatalf("done %v failed %v, want 1 and 1", done, failed)
		}
	})
	t.Run("reported failed by the gateway", func(t *testing.T) {
		w := newPurchaseWorld(t)
		c := otlptest.Start(t)
		w.e.Gateway.SetRefundErr(gateway.ErrUnavailable)
		short(t, w, "pay_m3")
		for range 2 {
			w.mustWebhook(t, rzpRefundEvent("refund.failed", "rfnd_bad", "pay_m3", purchaseAmount-1))
		}
		if done, failed := refunds(c); done != 0 || failed != 1 {
			t.Fatalf("done %v failed %v, want 0 and 1", done, failed)
		}
	})
}
