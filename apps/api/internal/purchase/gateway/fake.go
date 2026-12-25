package gateway

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"
)

// Fake is a Gateway for tests. It follows Razorpay's signature and payload rules (so tests sign and send real
// shaped webhooks) but never touches a network. It remembers what it was asked. Safe for concurrent use.
type Fake struct {
	mu sync.Mutex
	// ProviderName is returned by Name. Empty means "razorpay", the only provider tenants can configure today.
	ProviderName string
	// OrderErr and RefundErr make the next calls fail.
	OrderErr, RefundErr error
	// ListErr makes ListPayments fail. FetchErr makes FetchPayment fail.
	ListErr, FetchErr error
	// Payments is what FetchPayment answers, by payment id.
	Payments map[string]Payment

	orders  []OrderRequest
	refunds map[string]Refund // by refund key
	asked   []RefundRequest
	lists   [][2]time.Time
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
	if f.FetchErr != nil {
		return Payment{}, f.FetchErr
	}
	p, ok := f.Payments[id]
	if !ok {
		return Payment{}, ErrNotFound
	}
	return p, nil
}

// ListPayments implements Gateway. It answers the payments of Payments whose PaidAt is in [from, to), by id.
func (f *Fake) ListPayments(_ context.Context, _ Creds, from, to time.Time) ([]Payment, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lists = append(f.lists, [2]time.Time{from, to})
	if f.ListErr != nil {
		return nil, f.ListErr
	}
	var out []Payment
	for _, p := range f.Payments {
		if !p.PaidAt.Before(from) && p.PaidAt.Before(to) {
			out = append(out, p)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// SetFetchErr sets (or clears) the FetchPayment failure.
func (f *Fake) SetFetchErr(err error) { f.mu.Lock(); f.FetchErr = err; f.mu.Unlock() }

// SetListErr sets (or clears) the list failure.
func (f *Fake) SetListErr(err error) { f.mu.Lock(); f.ListErr = err; f.mu.Unlock() }

// ListCalls returns the [from, to) ranges ListPayments was asked for.
func (f *Fake) ListCalls() [][2]time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][2]time.Time(nil), f.lists...)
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
