package gateway

import (
	"context"
	"fmt"
	"net/http"
	"sync"
)

// Fake is a Gateway for tests. It follows Razorpay's signature and payload rules (so tests sign and send real
// shaped webhooks) but never touches a network. It remembers what it was asked. Safe for concurrent use.
type Fake struct {
	mu sync.Mutex
	// ProviderName is returned by Name. Empty means "razorpay", the only provider tenants can configure today.
	ProviderName string
	// OrderErr and RefundErr make the next calls fail.
	OrderErr, RefundErr error
	// Payments is what FetchPayment answers, by payment id.
	Payments map[string]Payment

	orders  []OrderRequest
	refunds map[string]Refund // by refund key
	asked   []RefundRequest
	seq     int
}

var _ Gateway = (*Fake)(nil)

// Name implements Gateway.
func (f *Fake) Name() string {
	if f.ProviderName != "" {
		return f.ProviderName
	}
	return RazorpayName
}

// CreateOrder implements Gateway.
func (f *Fake) CreateOrder(_ context.Context, c Creds, req OrderRequest) (Order, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.OrderErr != nil {
		return Order{}, f.OrderErr
	}
	f.orders = append(f.orders, req)
	f.seq++
	return Order{ID: fmt.Sprintf("order_fake_%d", f.seq), AmountPaise: req.AmountPaise, PublicKey: c["key_id"]}, nil
}

// VerifyPayment implements Gateway.
func (*Fake) VerifyPayment(c Creds, p PaymentProof) error { return verifyRazorpayProof(c, p) }

// VerifyWebhook implements Gateway.
func (*Fake) VerifyWebhook(c Creds, h http.Header, body []byte) (Event, error) {
	return verifyRazorpayWebhook(c, h, body)
}

// FetchPayment implements Gateway.
func (f *Fake) FetchPayment(_ context.Context, _ Creds, id string) (Payment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.Payments[id]
	if !ok {
		return Payment{}, ErrNotFound
	}
	return p, nil
}

// SetPayment makes FetchPayment answer p for p.ID.
func (f *Fake) SetPayment(p Payment) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.Payments == nil {
		f.Payments = map[string]Payment{}
	}
	if p.Currency == "" {
		p.Currency = "INR"
	}
	f.Payments[p.ID] = p
}

// Refund implements Gateway. A key that was refunded before gets the first answer back, like a real gateway.
func (f *Fake) Refund(_ context.Context, _ Creds, r RefundRequest) (Refund, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, r)
	if f.RefundErr != nil {
		return Refund{}, f.RefundErr
	}
	if got, ok := f.refunds[r.Key]; ok {
		return got, nil
	}
	if f.refunds == nil {
		f.refunds = map[string]Refund{}
	}
	f.seq++
	out := Refund{ID: fmt.Sprintf("rfnd_fake_%d", f.seq)}
	f.refunds[r.Key] = out
	return out, nil
}

// SetRefundErr sets (or clears) the refund failure.
func (f *Fake) SetRefundErr(err error) { f.mu.Lock(); f.RefundErr = err; f.mu.Unlock() }

// SetOrderErr sets (or clears) the order failure.
func (f *Fake) SetOrderErr(err error) { f.mu.Lock(); f.OrderErr = err; f.mu.Unlock() }

// Orders returns the orders created so far.
func (f *Fake) Orders() []OrderRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]OrderRequest(nil), f.orders...)
}

// RefundCalls returns every refund request received, including repeats.
func (f *Fake) RefundCalls() []RefundRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]RefundRequest(nil), f.asked...)
}

// DistinctRefunds is how many different refunds the fake really made (one per key).
func (f *Fake) DistinctRefunds() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.refunds)
}
