package flowtest

import (
	"bytes"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
)

// A retry of the same key that asks for the derived quantity instead of the amount is another request.
func TestPurchaseReplayWithOtherRequestModeIsAKeyConflict(t *testing.T) {
	w := newPurchaseWorld(t)
	key := Key("mode")
	body := w.body(t)
	first := w.e.Call(t, w.cust, "POST", "/v1/purchases", key, body)
	if first.Status != 201 {
		t.Fatalf("first: %d %v", first.Status, first.Body)
	}
	byQuantity := map[string]any{"metal": "gold", "quantity_mg": first.Body["quantity_mg"], "displayed_rate_paise_g": body["displayed_rate_paise_g"]}
	if r := w.e.Call(t, w.cust, "POST", "/v1/purchases", key, byQuantity); r.Status != 409 || r.ErrCode() != "idempotency_key_reused" {
		t.Fatalf("amount then quantity: %d %v", r.Status, r.Body)
	}
	// The same request still replays.
	if r := w.e.Call(t, w.cust, "POST", "/v1/purchases", key, body); r.Status != 200 || r.Str("uuid") != first.Str("uuid") {
		t.Fatalf("same request: %d %v", r.Status, r.Body)
	}
	// And the other way round.
	key2 := Key("mode2")
	second := w.e.Call(t, w.cust, "POST", "/v1/purchases", key2, byQuantity)
	if second.Status != 201 {
		t.Fatalf("by quantity: %d %v", second.Status, second.Body)
	}
	byAmount := map[string]any{"metal": "gold", "amount_paise": second.Body["amount_paise"], "displayed_rate_paise_g": body["displayed_rate_paise_g"]}
	if r := w.e.Call(t, w.cust, "POST", "/v1/purchases", key2, byAmount); r.Status != 409 || r.ErrCode() != "idempotency_key_reused" {
		t.Fatalf("quantity then amount: %d %v", r.Status, r.Body)
	}
}

// Money captured in another currency is never read as INR paise: no credit, full refund.
func TestPurchaseNonINRPaymentIsNeverCreditedAndIsRefunded(t *testing.T) {
	for _, via := range []string{"webhook", "confirm"} {
		t.Run(via, func(t *testing.T) {
			w := newPurchaseWorld(t)
			p := w.open(t)
			order := p.Str("order_id")
			at := w.e.Clock.Now()
			if via == "webhook" {
				body := bytes.Replace(rzpEvent("payment.captured", payment("pay_usd", order, purchaseAmount, at)), []byte(`"currency":"INR"`), []byte(`"currency":"USD"`), 1)
				if bytes.Contains(body, []byte(`"INR"`)) {
					t.Fatal("test body still says INR")
				}
				if r := w.mustWebhook(t, body); r.Status != 200 {
					t.Fatalf("webhook: %d %v", r.Status, r.Body)
				}
			} else {
				w.e.Gateway.SetPayment(gateway.Payment{ID: "pay_usd", OrderID: order, State: gateway.PaymentCaptured, AmountPaise: purchaseAmount, Currency: "USD", PaidAt: at})
				if r := w.e.Call(t, w.cust, "POST", "/v1/purchases/"+p.Str("uuid")+"/confirm", "", w.confirmBody(order, "pay_usd")); r.Status >= 500 {
					t.Fatalf("confirm: %d %v", r.Status, r.Body)
				}
			}
			if n := w.ledgerEntries(t); n != 0 {
				t.Fatalf("a USD payment credited %d entries", n)
			}
			w.wantBalance(t, 0)
			w.e.Events.Settle(t)
			s := w.state(t, p.Str("uuid"))
			if s.Str("state") != "refunded" {
				t.Fatalf("state: %v", s.Body)
			}
			if pay := s.Body["payments"].([]any)[0].(map[string]any); pay["reason"] != "currency_mismatch" {
				t.Fatalf("reason %v", pay["reason"])
			}
			w.checkLedger(t)
		})
	}
}
