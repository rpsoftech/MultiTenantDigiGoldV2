package sip

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"sync"
)

// ChargeStatus is what a provider says about one debit.
type ChargeStatus string

const (
	// ChargeSucceeded: the money is collected.
	ChargeSucceeded ChargeStatus = "succeeded"
	// ChargeFailed: the debit was refused for good (no balance, mandate revoked, ...).
	ChargeFailed ChargeStatus = "failed"
	// ChargePending: the provider has not decided yet. The same request is repeated until it does.
	ChargePending ChargeStatus = "pending"
)

// ChargeRequest asks a provider to debit the customer's mandate. Key is the run's uuid: asking again with the same
// key must return the first answer and never debit twice.
type ChargeRequest struct {
	Key         string
	MandateRef  string
	AmountPaise int64
}

// ChargeResult is the provider's answer. FailureCode is a short code such as "insufficient_funds", never free text.
type ChargeResult struct {
	Status            ChargeStatus
	ProviderPaymentID string
	FailureCode       string
}

// RefundRequest gives a collected debit back. Key makes it safe to repeat.
type RefundRequest struct {
	Key               string
	ProviderPaymentID string
	AmountPaise       int64
}

// Collector collects SIP money from a customer's mandate. A real gateway adapter implements it; Fake stands in for
// tests. A returned error means the provider could not be reached or answered nonsense: the call is repeated later
// with the same key. A refusal is a ChargeFailed result, not an error.
type Collector interface {
	Name() string
	Charge(ctx context.Context, req ChargeRequest) (ChargeResult, error)
	Refund(ctx context.Context, req RefundRequest) error
}

var providerName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// ErrUnknownProvider is returned for a payment provider name nobody registered.
var ErrUnknownProvider = errors.New("sip: unknown payment provider")

// Registry holds the collectors by provider name.
type Registry struct {
	mu   sync.RWMutex
	byID map[string]Collector
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{byID: map[string]Collector{}} }

// Register adds a collector under its name. A bad or repeated name is an error.
func (r *Registry) Register(c Collector) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := c.Name()
	if !providerName.MatchString(n) {
		return fmt.Errorf("sip: provider name %q must be lowercase letters, digits and underscores", n)
	}
	if _, dup := r.byID[n]; dup {
		return fmt.Errorf("sip: provider %q registered twice", n)
	}
	r.byID[n] = c
	return nil
}

// Get returns the collector with the name.
func (r *Registry) Get(name string) (Collector, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.byID[name]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownProvider, name)
	}
	return c, nil
}

// Names lists the registered providers.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.byID))
	for n := range r.byID {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

var failureCode = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)

// cleanCode keeps a provider's failure code only when it is a short machine code. It is stored and shown to the
// customer, so nothing else from a provider is trusted into it.
func cleanCode(c string) string {
	if failureCode.MatchString(c) {
		return c
	}
	return "payment_failed"
}
