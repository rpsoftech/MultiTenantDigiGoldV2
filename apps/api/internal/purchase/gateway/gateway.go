// Package gateway is the payment gateway seam of online purchases. A tenant pays through its own gateway account,
// so every call takes the tenant's credentials; the platform has no account of its own.
//
// Provider specific names and payload shapes stay inside the adapter of that provider. The purchase service sees
// only the types in this file. A provider is registered under its name (the same name the tenant's credentials are
// stored under, see tenantconfig) and every payment row keeps that name next to the provider's reference ids.
package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"
)

// Creds are the decrypted credential fields of one tenant for one provider. Never log or print them.
type Creds = map[string]string

// Errors an adapter returns.
var (
	// ErrBadSignature is a webhook or client proof that does not match the tenant's secret.
	ErrBadSignature = errors.New("gateway: signature does not match")
	// ErrNoWebhookSecret means the tenant stored no webhook secret, so a webhook cannot be trusted.
	ErrNoWebhookSecret = errors.New("gateway: no webhook secret is configured")
	// ErrBadPayload is a webhook body that cannot be read.
	ErrBadPayload = errors.New("gateway: unreadable webhook payload")
	// ErrNotFound is a payment the gateway does not know.
	ErrNotFound = errors.New("gateway: not found")
	// ErrUnavailable is a gateway that did not answer or answered with a server error. The caller may try again.
	ErrUnavailable = errors.New("gateway: unavailable")
	// ErrRejected is a request the gateway refused for good.
	ErrRejected = errors.New("gateway: rejected")
)

// OrderRequest asks the gateway to open an order for a fixed amount.
type OrderRequest struct {
	AmountPaise int64
	// Receipt is our own reference for the order (the purchase uuid). It is shown in the gateway dashboard.
	Receipt string
}

// Order is an order the gateway opened.
type Order struct {
	ID          string
	AmountPaise int64
	// PublicKey is the key the customer's checkout needs. It is public by design (it is not the secret).
	PublicKey string
}

// PaymentProof is what the customer's checkout hands back after paying. It proves only that the gateway paired the
// order and the payment; the amount and the state come from FetchPayment.
type PaymentProof struct {
	OrderID, PaymentID, Signature string
}

// PaymentState is the state of a payment at the gateway.
type PaymentState string

const (
	// PaymentCaptured is money in hand.
	PaymentCaptured PaymentState = "captured"
	// PaymentFailed is a payment that did not go through.
	PaymentFailed PaymentState = "failed"
	// PaymentPending is anything else: created, authorized, refunded.
	PaymentPending PaymentState = "pending"
)

// Payment is a payment as the gateway reports it.
type Payment struct {
	ID          string
	OrderID     string
	State       PaymentState
	AmountPaise int64
	Currency    string
	// PaidAt is the gateway's own time of the payment. Zero when it did not say.
	PaidAt        time.Time
	FailureReason string
	// AmountRefundedPaise is how much of the payment the gateway has given back, zero when nothing. Only the
	// reconciliation reads it; the purchase flow decides on State and AmountPaise.
	AmountRefundedPaise int64
}

// EventKind is what a webhook is about, after the adapter has translated it.
type EventKind string

const (
	EventPaymentCaptured EventKind = "payment.captured"
	EventPaymentFailed   EventKind = "payment.failed"
	EventRefundProcessed EventKind = "refund.processed"
	EventRefundFailed    EventKind = "refund.failed"
	// EventIgnored is a signed event this platform has no use for.
	EventIgnored EventKind = "ignored"
)

// Event is a verified webhook.
type Event struct {
	Kind EventKind
	// EventID is the gateway's id of the delivery, for the log.
	EventID string
	Payment Payment
	// RefundID is set for refund events.
	RefundID string
}

// RefundRequest returns the whole payment to the customer.
type RefundRequest struct {
	PaymentID   string
	AmountPaise int64
	// Key makes the refund idempotent at the gateway: the same key never refunds twice.
	Key string
}

// Refund is a refund the gateway accepted.
type Refund struct{ ID string }

// Gateway is one payment provider. Calls that reach the network honour the context's deadline.
type Gateway interface {
	// Name is the provider name, the key in the registry and in the tenant's credentials.
	Name() string
	CreateOrder(ctx context.Context, c Creds, req OrderRequest) (Order, error)
	// VerifyPayment checks the proof the customer's checkout returned.
	VerifyPayment(c Creds, p PaymentProof) error
	// VerifyWebhook checks the signature of a webhook with the tenant's webhook secret and reads the event. It makes
	// no network call. A bad signature is ErrBadSignature and nothing is parsed before it passes.
	VerifyWebhook(c Creds, h http.Header, body []byte) (Event, error)
	FetchPayment(ctx context.Context, c Creds, paymentID string) (Payment, error)
	// ListPayments returns every payment the gateway created in [from, to), all states, for the daily reconciliation.
	// It pages internally. A list that cannot be read in full is an error (ErrUnavailable), never a short answer.
	ListPayments(ctx context.Context, c Creds, from, to time.Time) ([]Payment, error)
	Refund(ctx context.Context, c Creds, r RefundRequest) (Refund, error)
}

// Registry maps a provider name to its adapter.
type Registry struct {
	mu sync.RWMutex
	m  map[string]Gateway
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{m: map[string]Gateway{}} }

// Register adds a gateway. A second gateway under the same name is an error.
func (r *Registry) Register(g Gateway) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if g == nil || g.Name() == "" {
		return errors.New("gateway: a gateway needs a name")
	}
	if _, dup := r.m[g.Name()]; dup {
		return fmt.Errorf("gateway: %q is registered twice", g.Name())
	}
	r.m[g.Name()] = g
	return nil
}

// Get returns the gateway of a provider name.
func (r *Registry) Get(name string) (Gateway, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	g, ok := r.m[name]
	return g, ok
}

// Names lists the registered providers, sorted.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.m))
	for n := range r.m {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
