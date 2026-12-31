package flowtest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// Online purchase flow tests. They run the real HTTP app, the real database and the real credential service; only the
// payment gateway is the fake. A real gateway call needs a shop's live credentials and was not made.

const purchaseAmount int64 = 600_000 // Rs 6,000, one gram at the test rate

var configActor = tenantconfig.Actor{IP: "10.0.0.9"}

// purchaseWorld is a configured tenant A with one customer.
type purchaseWorld struct {
	e     *Env
	cust  Session
	creds PaymentCreds
}

func newPurchaseWorld(t *testing.T) *purchaseWorld {
	t.Helper()
	e := New(t)
	return &purchaseWorld{e: e, cust: e.Customer(t, e.A, "9876540001"), creds: e.ConfigurePayments(t, e.A)}
}

// rateFor is the final rate per gram the server would quote this customer right now.
func (w *purchaseWorld) rateFor(t *testing.T, tn testutil.Tenant, c Session) int64 {
	t.Helper()
	q, err := w.e.Pricing.CreateQuote(w.e.Ctx(tn), pricing.QuoteRequest{CustomerUUID: c.UUID, Metal: pricing.Gold, AmountPaise: purchaseAmount})
	if err != nil {
		t.Fatal(err)
	}
	return q.Breakdown.FinalRatePaiseG
}

func (w *purchaseWorld) displayedRate(t *testing.T) int64 { return w.rateFor(t, w.e.A, w.cust) }

func (w *purchaseWorld) body(t *testing.T) map[string]any {
	return map[string]any{"metal": "gold", "amount_paise": purchaseAmount, "displayed_rate_paise_g": w.displayedRate(t)}
}

// open creates a purchase and fails the test unless it is made.
func (w *purchaseWorld) open(t *testing.T) Resp {
	t.Helper()
	r := w.e.Call(t, w.cust, "POST", "/v1/purchases", Key("buy"), w.body(t))
	if r.Status != 201 {
		t.Fatalf("create purchase: %d %v", r.Status, r.Body)
	}
	return r
}

type capturedPayment struct {
	ID, OrderID string
	Amount      int64
	At          time.Time
}

func payment(id, order string, amount int64, at time.Time) capturedPayment {
	return capturedPayment{ID: id, OrderID: order, Amount: amount, At: at}
}

func rzpEvent(event string, p capturedPayment) []byte {
	status := "captured"
	if event == "payment.failed" {
		status = "failed"
	}
	b, _ := json.Marshal(map[string]any{"entity": "event", "event": event, "payload": map[string]any{"payment": map[string]any{"entity": map[string]any{
		"id": p.ID, "order_id": p.OrderID, "amount": p.Amount, "currency": "INR", "status": status, "created_at": p.At.Unix(),
		"error_description": "bank said no"}}}})
	return b
}

func rzpRefundEvent(event, refundID, paymentID string, amount int64) []byte {
	b, _ := json.Marshal(map[string]any{"entity": "event", "event": event, "payload": map[string]any{"refund": map[string]any{"entity": map[string]any{
		"id": refundID, "payment_id": paymentID, "amount": amount}}}})
	return b
}

// webhook sends a body to a tenant's host, signed with secret. It never touches t, so it is safe on any goroutine.
func (w *purchaseWorld) webhook(tn testutil.Tenant, secret string, body []byte) (Resp, error) {
	return w.webhookSig(tn, gateway.SignRazorpay(secret, string(body)), body)
}

func (w *purchaseWorld) webhookSig(tn testutil.Tenant, sig string, body []byte) (Resp, error) {
	req := httptest.NewRequest("POST", "/v1/webhooks/payments/razorpay", bytes.NewReader(body))
	req.Host = tn.Domain
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Razorpay-Signature", sig)
	resp, err := w.e.App.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		return Resp{}, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return Resp{Status: resp.StatusCode, Body: m}, nil
}

func (w *purchaseWorld) mustWebhook(t *testing.T, body []byte) Resp {
	t.Helper()
	r, err := w.webhook(w.e.A, w.creds.WebhookSecret, body)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// confirmBody is the customer's checkout proof, signed the way the gateway signs it.
func (w *purchaseWorld) confirmBody(orderID, paymentID string) map[string]any {
	return map[string]any{"payment_id": paymentID, "signature": gateway.SignRazorpay(w.creds.KeySecret, orderID+"|"+paymentID)}
}

func (w *purchaseWorld) state(t *testing.T, id string) Resp {
	t.Helper()
	r := w.e.Call(t, w.cust, "GET", "/v1/purchases/"+id, "", nil)
	if r.Status != 200 {
		t.Fatalf("get purchase: %d %v", r.Status, r.Body)
	}
	return r
}

func (w *purchaseWorld) ledgerEntries(t *testing.T) int {
	return w.e.Count(t, `SELECT count(*) FROM ledger_entries l JOIN transactions t ON t.id = l.transaction_id WHERE t.type = 'buy_online'`)
}

func (w *purchaseWorld) wantBalance(t *testing.T, want int64) {
	t.Helper()
	if got := w.e.BalanceMg(t, w.cust.UUID, "gold"); got != want {
		t.Fatalf("balance %d mg, want %d", got, want)
	}
}

// checkLedger asserts no wallet is negative and no entry sits in another tenant's wallet.
func (w *purchaseWorld) checkLedger(t *testing.T) {
	t.Helper()
	if n := w.e.Count(t, `SELECT count(*) FROM wallets wa WHERE
		(SELECT COALESCE(SUM(quantity_mg),0) FROM ledger_entries l WHERE l.wallet_id = wa.id) < 0`); n != 0 {
		t.Fatal("a wallet went negative")
	}
	if n := w.e.Count(t, `SELECT count(*) FROM ledger_entries l JOIN wallets w ON w.id = l.wallet_id WHERE w.tenant_id <> l.tenant_id`); n != 0 {
		t.Fatalf("%d entries sit in another tenant's wallet", n)
	}
}

func TestPurchaseWebhookCreditsOnceAndRepeatsAreHarmless(t *testing.T) {
	w := newPurchaseWorld(t)
	p := w.open(t)
	if p.Str("state") != "awaiting_payment" || p.Str("order_id") == "" || p.Str("checkout_key") != w.creds.KeyID || p.Int("amount_paise") != purchaseAmount {
		t.Fatalf("purchase: %v", p.Body)
	}
	qty := p.Int("quantity_mg")
	if qty != 1000 {
		t.Fatalf("quantity %d mg, want 1000 for one gram", qty)
	}
	w.wantBalance(t, 0)

	body := rzpEvent("payment.captured", payment("pay_1", p.Str("order_id"), purchaseAmount, w.e.Clock.Now()))
	for i := 0; i < 4; i++ {
		if r := w.mustWebhook(t, body); r.Status != 200 || r.Str("status") != "applied" {
			t.Fatalf("webhook %d: %d %v", i, r.Status, r.Body)
		}
	}
	if n := w.ledgerEntries(t); n != 1 {
		t.Fatalf("%d ledger entries after 4 identical webhooks, want 1", n)
	}
	w.wantBalance(t, qty)
	got := w.state(t, p.Str("uuid"))
	if got.Str("state") != "paid" || got.Str("transaction_uuid") == "" {
		t.Fatalf("after payment: %v", got.Body)
	}
	if n := w.e.Count(t, `SELECT count(*) FROM purchase_payments WHERE status = 'credited' AND provider = 'razorpay' AND provider_payment_id = 'pay_1'`); n != 1 {
		t.Fatalf("%d payment rows", n)
	}
	// The ledger key is built from the gateway payment id.
	if n := w.e.Count(t, `SELECT count(*) FROM transactions WHERE idempotency_key = 'online_purchase:razorpay:pay_1' AND type = 'buy_online' AND payment_mode = 'online'`); n != 1 {
		t.Fatalf("ledger key not built from the payment id: %d", n)
	}
	w.e.Events.Settle(t)
	if n := w.e.Count(t, `SELECT count(*) FROM notifications WHERE kind = 'purchase.completed'`); n != 1 {
		t.Fatalf("%d purchase.completed messages, want 1", n)
	}
	w.checkLedger(t)
}

func TestPurchaseConfirmAndWebhookRaceCreditOnce(t *testing.T) {
	w := newPurchaseWorld(t)
	p := w.open(t)
	order := p.Str("order_id")
	at := w.e.Clock.Now()
	w.e.Gateway.SetPayment(gateway.Payment{ID: "pay_race", OrderID: order, State: gateway.PaymentCaptured, AmountPaise: purchaseAmount, PaidAt: at})
	body := rzpEvent("payment.captured", payment("pay_race", order, purchaseAmount, at))
	confirm := w.confirmBody(order, "pay_race")

	var wg sync.WaitGroup
	results := make([]Resp, 16)
	errs := make([]error, len(results))
	for i := range results {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if i%2 == 0 {
				results[i], errs[i] = w.webhook(w.e.A, w.creds.WebhookSecret, body)
			} else {
				results[i], errs[i] = w.e.TryCall(w.cust, "POST", "/v1/purchases/"+p.Str("uuid")+"/confirm", "", confirm)
			}
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
		if results[i].Status != 200 {
			t.Fatalf("call %d: %d %v", i, results[i].Status, results[i].Body)
		}
	}
	if n := w.ledgerEntries(t); n != 1 {
		t.Fatalf("%d ledger entries after a webhook and confirm race, want 1", n)
	}
	w.wantBalance(t, 1000)
	if n := w.e.Count(t, `SELECT count(*) FROM purchase_payments`); n != 1 {
		t.Fatalf("%d payment rows, want 1", n)
	}
	w.checkLedger(t)
}

func TestPurchaseBadSignatureAndWrongTenantSecretAreRejected(t *testing.T) {
	w := newPurchaseWorld(t)
	credsB := w.e.ConfigurePayments(t, w.e.B)
	p := w.open(t)
	body := rzpEvent("payment.captured", payment("pay_bad", p.Str("order_id"), purchaseAmount, w.e.Clock.Now()))
	good := gateway.SignRazorpay(w.creds.WebhookSecret, string(body))

	cases := []struct {
		name string
		send func() (Resp, error)
	}{
		{"tampered signature", func() (Resp, error) { return w.webhookSig(w.e.A, "00"+good[2:], body) }},
		{"empty signature", func() (Resp, error) { return w.webhookSig(w.e.A, "", body) }},
		{"signed with the key secret", func() (Resp, error) { return w.webhook(w.e.A, w.creds.KeySecret, body) }},
		{"signed with tenant B's webhook secret", func() (Resp, error) { return w.webhook(w.e.A, credsB.WebhookSecret, body) }},
		{"A's secret on B's host", func() (Resp, error) { return w.webhook(w.e.B, w.creds.WebhookSecret, body) }},
	}
	var first string
	for _, c := range cases {
		r, err := c.send()
		if err != nil {
			t.Fatal(err)
		}
		if r.Status != 401 || r.ErrCode() != "invalid_webhook" {
			t.Fatalf("%s: %d %v", c.name, r.Status, r.Body)
		}
		msg := fmt.Sprint(r.Body)
		if first == "" {
			first = msg
		} else if msg != first {
			t.Fatalf("%s: the answer differs, so it leaks which check failed: %q vs %q", c.name, msg, first)
		}
	}
	if n := w.ledgerEntries(t); n != 0 {
		t.Fatalf("a rejected webhook credited %d entries", n)
	}
	if n := w.e.Count(t, `SELECT count(*) FROM purchase_payments`); n != 0 {
		t.Fatalf("a rejected webhook wrote %d payment rows", n)
	}
	w.wantBalance(t, 0)
}

func TestPurchaseWebhookWithoutConfigOrSecretIsRejected(t *testing.T) {
	e := New(t)
	w := &purchaseWorld{e: e}
	body := rzpEvent("payment.captured", payment("pay_x", "order_x", 100, e.Clock.Now()))
	// Tenant B has no payment configuration at all.
	r, err := w.webhook(e.B, "anything", body)
	if err != nil || r.Status != 401 {
		t.Fatalf("no config: %v %d %v", err, r.Status, r.Body)
	}
	// Tenant A stored keys but no webhook secret: nothing can be trusted.
	if _, err := e.ProviderConfigs.Set(e.Ctx(e.A), configActor, tenantconfig.KindPayment, "razorpay",
		tenantconfig.Creds{"key_id": "k", "key_secret": "s"}); err != nil {
		t.Fatal(err)
	}
	if r, err = w.webhook(e.A, "", body); err != nil || r.Status != 401 {
		t.Fatalf("no webhook secret: %v %d %v", err, r.Status, r.Body)
	}
}

func TestPurchaseWithoutPaymentConfigIsRefusedClearly(t *testing.T) {
	e := New(t)
	cust := e.Customer(t, e.A, "9876540002")
	q, err := e.Pricing.CreateQuote(e.Ctx(e.A), pricing.QuoteRequest{CustomerUUID: cust.UUID, Metal: pricing.Gold, AmountPaise: purchaseAmount})
	if err != nil {
		t.Fatal(err)
	}
	body := map[string]any{"metal": "gold", "amount_paise": purchaseAmount, "displayed_rate_paise_g": q.Breakdown.FinalRatePaiseG}
	quotes := e.Count(t, `SELECT count(*) FROM rate_quotes`)
	r := e.Call(t, cust, "POST", "/v1/purchases", Key("nocfg"), body)
	if r.Status != 422 || r.ErrCode() != "payment_not_configured" {
		t.Fatalf("no config: %d %v", r.Status, r.Body)
	}
	if e.Count(t, `SELECT count(*) FROM purchases`) != 0 || e.Count(t, `SELECT count(*) FROM rate_quotes`) != quotes {
		t.Fatal("a purchase or a quote was written for a shop that cannot take payments")
	}
	if len(e.Gateway.Orders()) != 0 {
		t.Fatal("a gateway order was opened without configuration")
	}
	// Another tenant being configured never lends its account.
	e.ConfigurePayments(t, e.B)
	if r = e.Call(t, cust, "POST", "/v1/purchases", Key("nocfg2"), body); r.Status != 422 {
		t.Fatalf("after B was configured: %d %v", r.Status, r.Body)
	}
	// A revoked configuration is the same as none.
	e.ConfigurePayments(t, e.A)
	if _, err := e.ProviderConfigs.Revoke(e.Ctx(e.A), configActor, tenantconfig.KindPayment); err != nil {
		t.Fatal(err)
	}
	if r = e.Call(t, cust, "POST", "/v1/purchases", Key("nocfg3"), body); r.Status != 422 {
		t.Fatalf("after revoke: %d %v", r.Status, r.Body)
	}
	if len(e.Gateway.Orders()) != 0 {
		t.Fatal("a gateway order was opened without configuration")
	}
}

func TestPurchaseCreateIsIdempotentAndKeysDoNotCross(t *testing.T) {
	w := newPurchaseWorld(t)
	key := Key("same")
	body := w.body(t)
	first := w.e.Call(t, w.cust, "POST", "/v1/purchases", key, body)
	if first.Status != 201 {
		t.Fatalf("first: %d %v", first.Status, first.Body)
	}
	again := w.e.Call(t, w.cust, "POST", "/v1/purchases", key, body)
	if again.Status != 200 || again.Str("uuid") != first.Str("uuid") || again.Str("order_id") != first.Str("order_id") {
		t.Fatalf("replay: %d %v", again.Status, again.Body)
	}
	if w.e.Count(t, `SELECT count(*) FROM purchases`) != 1 || len(w.e.Gateway.Orders()) != 1 {
		t.Fatal("a replay made a second purchase or a second gateway order")
	}
	other := map[string]any{"metal": "gold", "amount_paise": purchaseAmount * 2, "displayed_rate_paise_g": body["displayed_rate_paise_g"]}
	if r := w.e.Call(t, w.cust, "POST", "/v1/purchases", key, other); r.Status != 409 || r.ErrCode() != "idempotency_key_reused" {
		t.Fatalf("same key, other amount: %d %v", r.Status, r.Body)
	}
	if r := w.e.Call(t, w.cust, "POST", "/v1/purchases", "short", body); r.Status != 400 {
		t.Fatalf("bad key: %d", r.Status)
	}
	// The order the gateway opened is for the locked amount, tagged with the purchase uuid.
	o := w.e.Gateway.Orders()[0]
	if o.AmountPaise != purchaseAmount || o.Receipt != first.Str("uuid") {
		t.Fatalf("gateway order %+v", o)
	}
}

func TestPurchaseSlippageLimit(t *testing.T) {
	w := newPurchaseWorld(t)
	rate := w.displayedRate(t)
	send := func(displayed int64) Resp {
		return w.e.Call(t, w.cust, "POST", "/v1/purchases", Key("slip"), map[string]any{"metal": "gold", "amount_paise": purchaseAmount, "displayed_rate_paise_g": displayed})
	}
	if r := send(rate - rate/50); r.Status != 409 || r.ErrCode() != "price_moved" { // 2% away, the limit is 0.5%
		t.Fatalf("2%% below: %d %v", r.Status, r.Body)
	}
	if r := send(rate + rate/50); r.Status != 409 || r.ErrCode() != "price_moved" {
		t.Fatalf("2%% above: %d %v", r.Status, r.Body)
	}
	if w.e.Count(t, `SELECT count(*) FROM purchases`) != 0 || len(w.e.Gateway.Orders()) != 0 {
		t.Fatal("a refused price still made a purchase")
	}
	if r := send(rate + rate/500); r.Status != 201 { // 0.2% away
		t.Fatalf("0.2%% off should pass: %d %v", r.Status, r.Body)
	}
	if r := w.e.Call(t, w.cust, "POST", "/v1/purchases", Key("nrate"), map[string]any{"metal": "gold", "amount_paise": purchaseAmount}); r.Status != 400 {
		t.Fatalf("no displayed rate: %d", r.Status)
	}
	// The quantity is what the server priced, whatever rate the client claimed.
	var qty, rateStored int64
	if err := w.e.DB.Admin.QueryRow(context.Background(), `SELECT quantity_mg, rate_paise_g FROM purchases`).Scan(&qty, &rateStored); err != nil {
		t.Fatal(err)
	}
	if rateStored != rate || qty != purchaseAmount*1000/rate {
		t.Fatalf("stored rate %d quantity %d, server rate %d", rateStored, qty, rate)
	}
}

func TestPurchaseAmountMismatchIsRefundedInFull(t *testing.T) {
	w := newPurchaseWorld(t)
	p := w.open(t)
	body := rzpEvent("payment.captured", payment("pay_short", p.Str("order_id"), purchaseAmount-100, w.e.Clock.Now()))
	if r := w.mustWebhook(t, body); r.Status != 200 {
		t.Fatalf("webhook: %d %v", r.Status, r.Body)
	}
	if n := w.ledgerEntries(t); n != 0 {
		t.Fatalf("an amount mismatch credited %d entries", n)
	}
	w.wantBalance(t, 0)
	if s := w.state(t, p.Str("uuid")); s.Str("state") != "refund_pending" {
		t.Fatalf("state: %v", s.Body)
	}
	w.e.Events.Settle(t)
	calls := w.e.Gateway.RefundCalls()
	if len(calls) != 1 || calls[0].PaymentID != "pay_short" || calls[0].AmountPaise != purchaseAmount-100 {
		t.Fatalf("refund calls %+v: the whole captured amount must go back", calls)
	}
	s := w.state(t, p.Str("uuid"))
	if s.Str("state") != "refunded" {
		t.Fatalf("state after refund: %v", s.Body)
	}
	if pay := s.Body["payments"].([]any)[0].(map[string]any); pay["reason"] != "amount_mismatch" {
		t.Fatalf("reason %v", pay["reason"])
	}
	if n := w.e.Count(t, `SELECT count(*) FROM audit_logs WHERE action IN ('purchase_refund_due','purchase_refunded')`); n != 2 {
		t.Fatalf("%d audit rows for the refund, want 2", n)
	}
	if n := w.e.Count(t, `SELECT count(*) FROM notifications WHERE kind = 'purchase.refunded'`); n != 1 {
		t.Fatalf("%d refund messages, want 1", n)
	}
	// A repeat of the webhook neither credits nor refunds again.
	for i := 0; i < 3; i++ {
		w.mustWebhook(t, body)
	}
	w.e.Events.Settle(t)
	if w.e.Gateway.DistinctRefunds() != 1 || len(w.e.Gateway.RefundCalls()) != 1 || w.ledgerEntries(t) != 0 {
		t.Fatalf("repeat changed things: refunds %d calls %d entries %d", w.e.Gateway.DistinctRefunds(), len(w.e.Gateway.RefundCalls()), w.ledgerEntries(t))
	}
	if n := w.e.Count(t, `SELECT count(*) FROM events WHERE event_type = 'purchase.refund_requested'`); n != 1 {
		t.Fatalf("%d refund events, want 1", n)
	}
	w.wantBalance(t, 0)
}

func TestPurchaseExpiredLockIsRefundedAndLateReportOfInTimePaymentIsCredited(t *testing.T) {
	t.Run("paid after the lock ran out", func(t *testing.T) {
		w := newPurchaseWorld(t)
		p := w.open(t)
		w.e.Clock.Advance(200 * time.Second) // the lock is 150 s
		body := rzpEvent("payment.captured", payment("pay_late", p.Str("order_id"), purchaseAmount, w.e.Clock.Now()))
		if r := w.mustWebhook(t, body); r.Status != 200 {
			t.Fatalf("webhook: %d %v", r.Status, r.Body)
		}
		w.wantBalance(t, 0)
		if w.ledgerEntries(t) != 0 {
			t.Fatal("a late payment was credited at the old rate")
		}
		w.e.Events.Settle(t)
		s := w.state(t, p.Str("uuid"))
		if s.Str("state") != "refunded" {
			t.Fatalf("state: %v", s.Body)
		}
		if pay := s.Body["payments"].([]any)[0].(map[string]any); pay["reason"] != "price lock expired" {
			t.Fatalf("reason %v", pay["reason"])
		}
		if c := w.e.Gateway.RefundCalls(); len(c) != 1 || c[0].AmountPaise != purchaseAmount {
			t.Fatalf("refunds %+v", c)
		}
		w.checkLedger(t)
	})
	t.Run("paid inside the lock but reported late", func(t *testing.T) {
		w := newPurchaseWorld(t)
		p := w.open(t)
		paidAt := w.e.Clock.Now().Add(30 * time.Second)
		w.e.Clock.Advance(10 * time.Minute) // the webhook is slow
		body := rzpEvent("payment.captured", payment("pay_slow", p.Str("order_id"), purchaseAmount, paidAt))
		if r := w.mustWebhook(t, body); r.Status != 200 {
			t.Fatalf("webhook: %d %v", r.Status, r.Body)
		}
		w.wantBalance(t, 1000)
		if len(w.e.Gateway.RefundCalls()) != 0 {
			t.Fatal("an in-time payment was refunded")
		}
	})
	t.Run("confirm path uses the gateway's time too", func(t *testing.T) {
		w := newPurchaseWorld(t)
		p := w.open(t)
		w.e.Clock.Advance(200 * time.Second)
		w.e.Gateway.SetPayment(gateway.Payment{ID: "pay_c", OrderID: p.Str("order_id"), State: gateway.PaymentCaptured, AmountPaise: purchaseAmount, PaidAt: w.e.Clock.Now()})
		r := w.e.Call(t, w.cust, "POST", "/v1/purchases/"+p.Str("uuid")+"/confirm", "", w.confirmBody(p.Str("order_id"), "pay_c"))
		if r.Status != 200 || r.Str("state") != "refund_pending" {
			t.Fatalf("confirm after expiry: %d %v", r.Status, r.Body)
		}
		w.wantBalance(t, 0)
	})
}

func TestPurchaseFailedPaymentDoesNotCreditAndOrderStaysOpen(t *testing.T) {
	w := newPurchaseWorld(t)
	p := w.open(t)
	order := p.Str("order_id")
	failed := rzpEvent("payment.failed", payment("pay_f", order, purchaseAmount, w.e.Clock.Now()))
	for i := 0; i < 2; i++ {
		if r := w.mustWebhook(t, failed); r.Status != 200 {
			t.Fatalf("failed webhook: %d %v", r.Status, r.Body)
		}
	}
	if w.ledgerEntries(t) != 0 || len(w.e.Gateway.RefundCalls()) != 0 {
		t.Fatal("a failed payment moved money or metal")
	}
	if s := w.state(t, p.Str("uuid")); s.Str("state") != "awaiting_payment" {
		t.Fatalf("state: %v", s.Body)
	}
	// The customer retries inside the lock and the second attempt succeeds.
	if r := w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_ok", order, purchaseAmount, w.e.Clock.Now()))); r.Status != 200 {
		t.Fatalf("captured: %d", r.Status)
	}
	w.wantBalance(t, 1000)
	// A failed notice for a payment that is already credited changes nothing, even delivered late.
	w.mustWebhook(t, rzpEvent("payment.failed", payment("pay_ok", order, purchaseAmount, w.e.Clock.Now())))
	w.wantBalance(t, 1000)
	if n := w.e.Count(t, `SELECT count(*) FROM purchase_payments WHERE status = 'credited'`); n != 1 {
		t.Fatalf("%d credited payments", n)
	}
	// A payment reported failed and then captured is settled in place.
	p2 := w.open(t)
	o2 := p2.Str("order_id")
	w.mustWebhook(t, rzpEvent("payment.failed", payment("pay_flip", o2, purchaseAmount, w.e.Clock.Now())))
	w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_flip", o2, purchaseAmount, w.e.Clock.Now())))
	w.wantBalance(t, 2000)
	if n := w.e.Count(t, `SELECT count(*) FROM purchase_payments WHERE provider_payment_id = 'pay_flip'`); n != 1 {
		t.Fatalf("%d rows for one payment id", n)
	}
	w.checkLedger(t)
}

func TestPurchaseSecondPaymentOnPaidOrderIsRefunded(t *testing.T) {
	w := newPurchaseWorld(t)
	p := w.open(t)
	order := p.Str("order_id")
	w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_a", order, purchaseAmount, w.e.Clock.Now())))
	w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_b", order, purchaseAmount, w.e.Clock.Now())))
	w.wantBalance(t, 1000)
	w.e.Events.Settle(t)
	c := w.e.Gateway.RefundCalls()
	if len(c) != 1 || c[0].PaymentID != "pay_b" {
		t.Fatalf("refund calls %+v", c)
	}
	if s := w.state(t, p.Str("uuid")); s.Str("state") != "paid" {
		t.Fatalf("a duplicate payment must not change a paid order: %v", s.Body)
	}
}

func TestPurchaseRefundFailureStatesAreVisible(t *testing.T) {
	t.Run("transient gateway errors are retried", func(t *testing.T) {
		w := newPurchaseWorld(t)
		p := w.open(t)
		w.e.Gateway.SetRefundErr(gateway.ErrUnavailable)
		w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_t", p.Str("order_id"), purchaseAmount-1, w.e.Clock.Now())))
		if _, err := w.e.Events.Consumer.Drain(context.Background()); err != nil {
			t.Fatal(err)
		}
		if s := w.state(t, p.Str("uuid")); s.Str("state") != "refund_pending" {
			t.Fatalf("while the gateway is down: %v", s.Body)
		}
		w.e.Gateway.SetRefundErr(nil)
		w.e.Events.Settle(t)
		if s := w.state(t, p.Str("uuid")); s.Str("state") != "refunded" {
			t.Fatalf("after recovery: %v", s.Body)
		}
		if w.e.Gateway.DistinctRefunds() != 1 {
			t.Fatalf("%d refunds", w.e.Gateway.DistinctRefunds())
		}
	})
	t.Run("a refusal marks the payment for staff", func(t *testing.T) {
		w := newPurchaseWorld(t)
		p := w.open(t)
		w.e.Gateway.SetRefundErr(gateway.ErrRejected)
		w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_r", p.Str("order_id"), purchaseAmount-1, w.e.Clock.Now())))
		w.e.Events.Settle(t)
		if s := w.state(t, p.Str("uuid")); s.Str("state") != "refund_failed" {
			t.Fatalf("state: %v", s.Body)
		}
		if n := w.e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'purchase_refund_failed'`); n != 1 {
			t.Fatalf("%d audit rows", n)
		}
		w.wantBalance(t, 0)
	})
	t.Run("the refund webhook completes a manual refund", func(t *testing.T) {
		w := newPurchaseWorld(t)
		p := w.open(t)
		w.e.Gateway.SetRefundErr(gateway.ErrRejected)
		w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_w", p.Str("order_id"), purchaseAmount-1, w.e.Clock.Now())))
		w.e.Events.Settle(t)
		// Staff refunded by hand in the gateway dashboard; the gateway reports it.
		for i := 0; i < 2; i++ {
			if r := w.mustWebhook(t, rzpRefundEvent("refund.processed", "rfnd_manual", "pay_w", purchaseAmount-1)); r.Status != 200 {
				t.Fatalf("refund webhook: %d", r.Status)
			}
		}
		if s := w.state(t, p.Str("uuid")); s.Str("state") != "refunded" {
			t.Fatalf("state: %v", s.Body)
		}
		w.e.Events.Settle(t)
		if n := w.e.Count(t, `SELECT count(*) FROM notifications WHERE kind = 'purchase.refunded'`); n != 1 {
			t.Fatalf("%d refund messages for one refund", n)
		}
		// A refund the shop made on its own for a credited payment is not ours to book.
		q := w.open(t)
		w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_ok2", q.Str("order_id"), purchaseAmount, w.e.Clock.Now())))
		w.mustWebhook(t, rzpRefundEvent("refund.processed", "rfnd_x", "pay_ok2", purchaseAmount))
		if s := w.state(t, q.Str("uuid")); s.Str("state") != "paid" {
			t.Fatalf("state: %v", s.Body)
		}
	})
}

func TestPurchaseConfirmChecksProofAndOwnership(t *testing.T) {
	w := newPurchaseWorld(t)
	p := w.open(t)
	order := p.Str("order_id")
	path := "/v1/purchases/" + p.Str("uuid") + "/confirm"
	w.e.Gateway.SetPayment(gateway.Payment{ID: "pay_p", OrderID: order, State: gateway.PaymentCaptured, AmountPaise: purchaseAmount, PaidAt: w.e.Clock.Now()})

	bad := map[string]any{"payment_id": "pay_p", "signature": "deadbeef"}
	if r := w.e.Call(t, w.cust, "POST", path, "", bad); r.Status != 422 || r.ErrCode() != "bad_payment_proof" {
		t.Fatalf("bad proof: %d %v", r.Status, r.Body)
	}
	wrongOrder := map[string]any{"payment_id": "pay_p", "signature": gateway.SignRazorpay(w.creds.KeySecret, "order_other|pay_p")}
	if r := w.e.Call(t, w.cust, "POST", path, "", wrongOrder); r.Status != 422 {
		t.Fatalf("proof for another order: %d", r.Status)
	}
	// A payment of another order, even with a proof that matches this order, is not accepted.
	w.e.Gateway.SetPayment(gateway.Payment{ID: "pay_o", OrderID: "order_elsewhere", State: gateway.PaymentCaptured, AmountPaise: purchaseAmount, PaidAt: w.e.Clock.Now()})
	if r := w.e.Call(t, w.cust, "POST", path, "", map[string]any{"payment_id": "pay_o", "signature": gateway.SignRazorpay(w.creds.KeySecret, order+"|pay_o")}); r.Status != 422 {
		t.Fatalf("payment of another order: %d %v", r.Status, r.Body)
	}
	if w.ledgerEntries(t) != 0 {
		t.Fatal("a bad proof credited metal")
	}
	// Another customer of the same tenant cannot confirm or read it.
	other := w.e.Customer(t, w.e.A, "9876540003")
	if r := w.e.Call(t, other, "POST", path, "", w.confirmBody(order, "pay_p")); r.Status != 404 {
		t.Fatalf("another customer confirm: %d %v", r.Status, r.Body)
	}
	if r := w.e.Call(t, other, "GET", "/v1/purchases/"+p.Str("uuid"), "", nil); r.Status != 404 {
		t.Fatalf("another customer read: %d", r.Status)
	}
	// A pending payment changes nothing.
	w.e.Gateway.SetPayment(gateway.Payment{ID: "pay_p", OrderID: order, State: gateway.PaymentPending, AmountPaise: purchaseAmount})
	if r := w.e.Call(t, w.cust, "POST", path, "", w.confirmBody(order, "pay_p")); r.Status != 200 || r.Str("state") != "awaiting_payment" {
		t.Fatalf("pending: %d %v", r.Status, r.Body)
	}
	w.wantBalance(t, 0)
	w.e.Gateway.SetPayment(gateway.Payment{ID: "pay_p", OrderID: order, State: gateway.PaymentCaptured, AmountPaise: purchaseAmount, PaidAt: w.e.Clock.Now()})
	if r := w.e.Call(t, w.cust, "POST", path, "", w.confirmBody(order, "pay_p")); r.Status != 200 || r.Str("state") != "paid" {
		t.Fatalf("captured: %d %v", r.Status, r.Body)
	}
	w.wantBalance(t, 1000)
}

func TestPurchaseTenantIsolation(t *testing.T) {
	w := newPurchaseWorld(t)
	credsB := w.e.ConfigurePayments(t, w.e.B)
	custB := w.e.Customer(t, w.e.B, "9876540001") // same phone, other tenant
	p := w.open(t)
	order := p.Str("order_id")

	// Tenant B's customer cannot see A's purchase.
	if r := w.e.Call(t, custB, "GET", "/v1/purchases/"+p.Str("uuid"), "", nil); r.Status != 404 {
		t.Fatalf("B reads A's purchase: %d", r.Status)
	}
	// B's gateway account reports a payment for A's order id, correctly signed with B's secret: B has no such order.
	r, err := w.webhook(w.e.B, credsB.WebhookSecret, rzpEvent("payment.captured", payment("pay_x", order, purchaseAmount, w.e.Clock.Now())))
	if err != nil || r.Status != 200 || r.Str("status") != "ignored" {
		t.Fatalf("B's webhook for A's order: %v %d %v", err, r.Status, r.Body)
	}
	if w.ledgerEntries(t) != 0 || w.e.Count(t, `SELECT count(*) FROM purchase_payments`) != 0 {
		t.Fatal("tenant B's webhook touched tenant A's purchase")
	}
	// B buys with the same key as A; the two purchases are independent.
	key := Key("iso")
	rb := w.e.Call(t, custB, "POST", "/v1/purchases", key, map[string]any{"metal": "gold", "amount_paise": purchaseAmount, "displayed_rate_paise_g": w.rateFor(t, w.e.B, custB)})
	ra := w.e.Call(t, w.cust, "POST", "/v1/purchases", key, w.body(t))
	if rb.Status != 201 || ra.Status != 201 || rb.Str("uuid") == ra.Str("uuid") {
		t.Fatalf("same key in two tenants: %d %d", rb.Status, ra.Status)
	}
	if rb.Str("checkout_key") != credsB.KeyID || ra.Str("checkout_key") != w.creds.KeyID {
		t.Fatal("an order was opened with another tenant's account")
	}
	// Each tenant's payment lands in its own wallet.
	w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_a1", ra.Str("order_id"), purchaseAmount, w.e.Clock.Now())))
	if _, err := w.webhook(w.e.B, credsB.WebhookSecret, rzpEvent("payment.captured", payment("pay_b1", rb.Str("order_id"), purchaseAmount, w.e.Clock.Now()))); err != nil {
		t.Fatal(err)
	}
	w.wantBalance(t, 1000)
	if got := w.e.BalanceMg(t, custB.UUID, "gold"); got != 1000 {
		t.Fatalf("B's balance %d", got)
	}
	w.checkLedger(t)
}

func TestPurchaseGatewayOrderFailureCanBeRetriedWithTheSameKey(t *testing.T) {
	w := newPurchaseWorld(t)
	key := Key("retry")
	body := w.body(t)
	w.e.Gateway.SetOrderErr(gateway.ErrUnavailable)
	if r := w.e.Call(t, w.cust, "POST", "/v1/purchases", key, body); r.Status != 502 || r.ErrCode() != "gateway_unavailable" {
		t.Fatalf("gateway down: %d %v", r.Status, r.Body)
	}
	if w.e.Count(t, `SELECT count(*) FROM purchases WHERE provider_order_id IS NULL`) != 1 {
		t.Fatal("the purchase should wait for its order")
	}
	w.e.Gateway.SetOrderErr(nil)
	r := w.e.Call(t, w.cust, "POST", "/v1/purchases", key, body)
	if r.Status != 200 || r.Str("order_id") == "" {
		t.Fatalf("retry: %d %v", r.Status, r.Body)
	}
	if w.e.Count(t, `SELECT count(*) FROM purchases`) != 1 {
		t.Fatal("the retry made a second purchase")
	}
	// A retry after the lock ran out does not open an order at a stale price.
	key2 := Key("retry2")
	w.e.Gateway.SetOrderErr(gateway.ErrUnavailable)
	w.e.Call(t, w.cust, "POST", "/v1/purchases", key2, body)
	w.e.Gateway.SetOrderErr(nil)
	w.e.Clock.Advance(200 * time.Second)
	if r := w.e.Call(t, w.cust, "POST", "/v1/purchases", key2, body); r.Status != 410 || r.ErrCode() != "lock_expired" {
		t.Fatalf("stale retry: %d %v", r.Status, r.Body)
	}
}

func TestPurchaseKYCLimitAppliesBeforeAnythingIsLocked(t *testing.T) {
	w := newPurchaseWorld(t)
	rate := w.displayedRate(t) // read before the limit is lowered: the quote itself would be refused after
	if _, err := w.e.DB.Admin.Exec(context.Background(), `UPDATE customers SET kyc_tier = 'none' WHERE uuid = $1::uuid`, w.cust.UUID); err != nil {
		t.Fatal(err)
	}
	if _, err := w.e.DB.Admin.Exec(context.Background(), `UPDATE pricing_settings SET max_txn_paise_no_kyc = 100000 WHERE tenant_id = $1`, w.e.A.ID); err != nil {
		t.Fatal(err)
	}
	r := w.e.Call(t, w.cust, "POST", "/v1/purchases", Key("kyc"), map[string]any{"metal": "gold", "amount_paise": purchaseAmount, "displayed_rate_paise_g": rate})
	if r.Status != 422 || r.ErrCode() != "kyc_required" {
		t.Fatalf("over the no-KYC limit: %d %v", r.Status, r.Body)
	}
	if w.e.Count(t, `SELECT count(*) FROM purchases`) != 0 || len(w.e.Gateway.Orders()) != 0 {
		t.Fatal("a purchase was opened above the KYC limit")
	}
}

func TestPurchaseStaffAndAnonymousCannotBuy(t *testing.T) {
	w := newPurchaseWorld(t)
	staff := w.e.Staff(t, w.e.A, "s@a.test", "owner")
	if r := w.e.Call(t, staff, "POST", "/v1/purchases", Key("staff"), w.body(t)); r.Status != 403 {
		t.Fatalf("staff: %d %v", r.Status, r.Body)
	}
	if r := w.e.CallTenant(t, w.e.A, "", "POST", "/v1/purchases", Key("anon"), w.body(t)); r.Status != 401 {
		t.Fatalf("anonymous: %d", r.Status)
	}
}

func TestPurchaseEventsAndAuditCarryNoSecrets(t *testing.T) {
	w := newPurchaseWorld(t)
	p := w.open(t)
	w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_s", p.Str("order_id"), purchaseAmount-5, w.e.Clock.Now())))
	w.e.Events.Settle(t)
	for _, secret := range []string{w.creds.KeySecret, w.creds.WebhookSecret} {
		if n := w.e.Count(t, `SELECT count(*) FROM events WHERE payload::text LIKE '%' || $1 || '%'`, secret); n != 0 {
			t.Fatal("an event holds a gateway secret")
		}
		if n := w.e.Count(t, `SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%' || $1 || '%'`, secret); n != 0 {
			t.Fatal("an audit row holds a gateway secret")
		}
		if bytes.Contains(w.e.ConfigLog.Bytes(), []byte(secret)) {
			t.Fatal("the log holds a gateway secret")
		}
	}
}

func gatewayCaptured(id, order string, at time.Time) gateway.Payment {
	return gateway.Payment{ID: id, OrderID: order, State: gateway.PaymentCaptured, AmountPaise: purchaseAmount, PaidAt: at}
}
