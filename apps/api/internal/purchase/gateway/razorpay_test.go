package gateway

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// These tests run the adapter against a stub that follows Razorpay's documented request and answer shapes. They do
// not prove the live service accepts the calls: that needs a shop's real credentials.

var testCreds = Creds{"key_id": "rzp_test_k", "key_secret": "ksecret", "webhook_secret": "wsecret"}

func stub(t *testing.T, h http.HandlerFunc) *Razorpay {
	t.Helper()
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return &Razorpay{BaseURL: s.URL, HTTP: s.Client()}
}

func TestSignatureKnownVector(t *testing.T) {
	// The published HMAC-SHA256 test vector (RFC 4231 style, key "key").
	const want = "f7bc83f430538424b13298e6aa6fb143ef4d59a14946175997479dbc2d1a3cd8"
	if got := SignRazorpay("key", "The quick brown fox jumps over the lazy dog"); got != want {
		t.Fatalf("signature %q, want %q", got, want)
	}
	if SignRazorpay("k", "abc") == SignRazorpay("k2", "abc") || SignRazorpay("k", "abc") == SignRazorpay("k", "abd") {
		t.Fatal("the signature ignores its inputs")
	}
}

func TestVerifyPayment(t *testing.T) {
	r := &Razorpay{}
	good := SignRazorpay("ksecret", "order_1|pay_1")
	if err := r.VerifyPayment(testCreds, PaymentProof{OrderID: "order_1", PaymentID: "pay_1", Signature: good}); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]PaymentProof{
		"other payment": {OrderID: "order_1", PaymentID: "pay_2", Signature: good},
		"other order":   {OrderID: "order_2", PaymentID: "pay_1", Signature: good},
		"no signature":  {OrderID: "order_1", PaymentID: "pay_1"},
		"webhook key":   {OrderID: "order_1", PaymentID: "pay_1", Signature: SignRazorpay("wsecret", "order_1|pay_1")},
	} {
		if err := r.VerifyPayment(testCreds, p); !errors.Is(err, ErrBadSignature) {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if err := r.VerifyPayment(Creds{}, PaymentProof{OrderID: "o", PaymentID: "p", Signature: SignRazorpay("", "o|p")}); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("empty secret: %v", err)
	}
}

func TestVerifyWebhook(t *testing.T) {
	r := &Razorpay{}
	body := []byte(`{"event":"payment.captured","payload":{"payment":{"entity":{"id":"pay_1","order_id":"order_1","amount":50000,"currency":"INR","status":"captured","created_at":1700000000}}}}`)
	h := http.Header{}
	h.Set("X-Razorpay-Signature", SignRazorpay("wsecret", string(body)))
	h.Set("X-Razorpay-Event-Id", "evt_1")
	ev, err := r.VerifyWebhook(testCreds, h, body)
	if err != nil {
		t.Fatal(err)
	}
	if ev.Kind != EventPaymentCaptured || ev.EventID != "evt_1" || ev.Payment.ID != "pay_1" || ev.Payment.OrderID != "order_1" ||
		ev.Payment.AmountPaise != 50000 || ev.Payment.State != PaymentCaptured || !ev.Payment.PaidAt.Equal(time.Unix(1700000000, 0)) {
		t.Fatalf("event %+v", ev)
	}
	// One changed byte of the body breaks the signature.
	if _, err := r.VerifyWebhook(testCreds, h, append([]byte(" "), body...)); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("changed body: %v", err)
	}
	// Without a stored webhook secret nothing can be trusted, even a signature made with an empty key.
	h2 := http.Header{}
	h2.Set("X-Razorpay-Signature", SignRazorpay("", string(body)))
	if _, err := r.VerifyWebhook(Creds{"key_id": "k", "key_secret": "s"}, h2, body); !errors.Is(err, ErrNoWebhookSecret) {
		t.Fatalf("no webhook secret: %v", err)
	}
	// A signed body that is not an event is a bad payload, not a bad signature.
	junk := []byte("not json")
	h3 := http.Header{}
	h3.Set("X-Razorpay-Signature", SignRazorpay("wsecret", string(junk)))
	if _, err := r.VerifyWebhook(testCreds, h3, junk); !errors.Is(err, ErrBadPayload) {
		t.Fatalf("junk: %v", err)
	}
}

func TestParseEvents(t *testing.T) {
	cases := map[string]struct {
		body string
		kind EventKind
	}{
		"failed":   {`{"event":"payment.failed","payload":{"payment":{"entity":{"id":"p","order_id":"o","amount":1,"status":"failed","error_description":"no funds"}}}}`, EventPaymentFailed},
		"refunded": {`{"event":"refund.processed","payload":{"refund":{"entity":{"id":"r","payment_id":"p","amount":5}}}}`, EventRefundProcessed},
		"refund x": {`{"event":"refund.failed","payload":{"refund":{"entity":{"id":"r","payment_id":"p","amount":5}}}}`, EventRefundFailed},
		"other":    {`{"event":"order.paid","payload":{}}`, EventIgnored},
	}
	for name, c := range cases {
		ev, err := parseRazorpayEvent([]byte(c.body))
		if err != nil || ev.Kind != c.kind {
			t.Fatalf("%s: %+v %v", name, ev, err)
		}
	}
	// An authorized (not captured) payment is not money in hand and is never reported as captured.
	ev, _ := parseRazorpayEvent([]byte(`{"event":"payment.authorized","payload":{"payment":{"entity":{"id":"p","status":"authorized"}}}}`))
	if ev.Kind != EventIgnored {
		t.Fatalf("authorized: %+v", ev)
	}
}

func TestCreateOrder(t *testing.T) {
	var got map[string]any
	r := stub(t, func(w http.ResponseWriter, req *http.Request) {
		user, pass, _ := req.BasicAuth()
		if req.Method != "POST" || req.URL.Path != "/v1/orders" || user != "rzp_test_k" || pass != "ksecret" {
			t.Errorf("request %s %s as %q", req.Method, req.URL.Path, user)
		}
		b, _ := io.ReadAll(req.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = w.Write([]byte(`{"id":"order_9","amount":60000,"currency":"INR"}`))
	})
	o, err := r.CreateOrder(context.Background(), testCreds, OrderRequest{AmountPaise: 60000, Receipt: "rcpt-1"})
	if err != nil || o.ID != "order_9" || o.PublicKey != "rzp_test_k" || o.AmountPaise != 60000 {
		t.Fatalf("%+v %v", o, err)
	}
	if got["amount"] != float64(60000) || got["currency"] != "INR" || got["receipt"] != "rcpt-1" {
		t.Fatalf("body %v", got)
	}
	if _, err := r.CreateOrder(context.Background(), testCreds, OrderRequest{AmountPaise: 0}); !errors.Is(err, ErrRejected) {
		t.Fatalf("zero amount: %v", err)
	}
	// The gateway echoing another amount is not trusted.
	bad := stub(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"id":"order_9","amount":1}`)) })
	if _, err := bad.CreateOrder(context.Background(), testCreds, OrderRequest{AmountPaise: 60000}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("amount echo: %v", err)
	}
}

func TestErrorMapping(t *testing.T) {
	status := 0
	r := stub(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"error":{"description":"nope"}}`))
	})
	for code, want := range map[int]error{404: ErrNotFound, 400: ErrRejected, 401: ErrRejected, 429: ErrUnavailable, 500: ErrUnavailable, 503: ErrUnavailable} {
		status = code
		if _, err := r.FetchPayment(context.Background(), testCreds, "pay_1"); !errors.Is(err, want) {
			t.Fatalf("status %d: %v, want %v", code, err, want)
		}
	}
	if _, err := r.FetchPayment(context.Background(), Creds{}, "pay_1"); !errors.Is(err, ErrRejected) {
		t.Fatalf("no key: %v", err)
	}
	// A deadline is honoured: the call fails as unavailable instead of hanging.
	slow := stub(t, func(w http.ResponseWriter, req *http.Request) { <-req.Context().Done() })
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := slow.FetchPayment(ctx, testCreds, "pay_1"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("deadline: %v", err)
	}
}

func TestFetchPaymentAndRefund(t *testing.T) {
	var refundKey string
	var refundBody map[string]any
	r := stub(t, func(w http.ResponseWriter, req *http.Request) {
		switch {
		case req.Method == "GET" && req.URL.Path == "/v1/payments/pay_1":
			_, _ = w.Write([]byte(`{"id":"pay_1","order_id":"order_1","amount":7000,"currency":"INR","status":"captured","created_at":1700000000}`))
		case req.Method == "POST" && req.URL.Path == "/v1/payments/pay_1/refund":
			refundKey = req.Header.Get("X-Refund-Idempotency")
			b, _ := io.ReadAll(req.Body)
			_ = json.Unmarshal(b, &refundBody)
			_, _ = w.Write([]byte(`{"id":"rfnd_1","payment_id":"pay_1","amount":7000}`))
		default:
			t.Errorf("unexpected %s %s", req.Method, req.URL.Path)
		}
	})
	p, err := r.FetchPayment(context.Background(), testCreds, "pay_1")
	if err != nil || p.State != PaymentCaptured || p.OrderID != "order_1" || p.AmountPaise != 7000 {
		t.Fatalf("%+v %v", p, err)
	}
	rf, err := r.Refund(context.Background(), testCreds, RefundRequest{PaymentID: "pay_1", AmountPaise: 7000, Key: "key-1"})
	if err != nil || rf.ID != "rfnd_1" || refundKey != "key-1" || refundBody["amount"] != float64(7000) {
		t.Fatalf("%+v %v %q %v", rf, err, refundKey, refundBody)
	}
}

func TestRegistry(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(&Fake{}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(&Fake{}); err == nil {
		t.Fatal("a second gateway under one name was accepted")
	}
	if err := reg.Register(&Razorpay{}); err == nil {
		t.Fatal("the fake registers as razorpay, so razorpay must collide")
	}
	if g, ok := reg.Get("razorpay"); !ok || g.Name() != "razorpay" {
		t.Fatal("lookup")
	}
	if _, ok := reg.Get("stripe"); ok {
		t.Fatal("unknown provider found")
	}
}

func TestFakeRefundIsIdempotentPerKey(t *testing.T) {
	f := &Fake{}
	a, _ := f.Refund(context.Background(), nil, RefundRequest{PaymentID: "p", AmountPaise: 1, Key: "k"})
	b, _ := f.Refund(context.Background(), nil, RefundRequest{PaymentID: "p", AmountPaise: 1, Key: "k"})
	if a.ID != b.ID || f.DistinctRefunds() != 1 || len(f.RefundCalls()) != 2 {
		t.Fatalf("%v %v %d %d", a, b, f.DistinctRefunds(), len(f.RefundCalls()))
	}
}

func TestErrStringNeverFormatsNil(t *testing.T) {
	if got := errString(errors.New("plain")); got != "plain" {
		t.Fatalf("unwrapped error: %q", got)
	}
	if got := errString(fmt.Errorf("outer: %w", errors.New("inner"))); got != "inner" {
		t.Fatalf("wrapped error: %q", got)
	}
}

func TestPaymentCurrencyIsNormalised(t *testing.T) {
	p := rzpPayment{ID: "pay_1", Currency: "usd"}.toPayment()
	if p.Currency != "USD" {
		t.Fatalf("currency %q", p.Currency)
	}
}
