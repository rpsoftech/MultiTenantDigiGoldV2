package sip

import (
	"context"
	"fmt"
	"sync"
)

// Fake is a Collector for tests. It answers from a script, remembers the first answer for every key like a real
// provider does, and records what it was asked. Safe for concurrent use.
type Fake struct {
	mu sync.Mutex
	// ProviderName is returned by Name. Empty means "fake".
	ProviderName string
	// Script gives the answer for a request that has no settled answer yet. Nil means success.
	Script func(req ChargeRequest, call int) (ChargeResult, error)
	// RefundErr, when set, makes Refund fail.
	RefundErr error

	settled  map[string]ChargeResult
	calls    []ChargeRequest
	refunds  []RefundRequest
	refunded map[string]bool
	seq      int
}

// Name implements Collector.
func (f *Fake) Name() string {
	if f.ProviderName != "" {
		return f.ProviderName
	}
	return "fake"
}

// Charge implements Collector. A succeeded or failed answer is final for the key; a pending one is asked again.
func (f *Fake) Charge(_ context.Context, req ChargeRequest) (ChargeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, req)
	if res, ok := f.settled[req.Key]; ok {
		return res, nil
	}
	res := ChargeResult{Status: ChargeSucceeded}
	if f.Script != nil {
		var err error
		if res, err = f.Script(req, len(f.calls)); err != nil {
			return ChargeResult{}, err
		}
	}
	if res.Status == ChargeSucceeded && res.ProviderPaymentID == "" {
		f.seq++
		res.ProviderPaymentID = fmt.Sprintf("fakepay_%d", f.seq)
	}
	if res.Status != ChargePending {
		if f.settled == nil {
			f.settled = map[string]ChargeResult{}
		}
		f.settled[req.Key] = res
	}
	return res, nil
}

// Refund implements Collector. Repeating a key refunds once.
func (f *Fake) Refund(_ context.Context, req RefundRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.RefundErr != nil {
		return f.RefundErr
	}
	if f.refunded == nil {
		f.refunded = map[string]bool{}
	}
	if f.refunded[req.Key] {
		return nil
	}
	f.refunded[req.Key] = true
	f.refunds = append(f.refunds, req)
	return nil
}

// Calls returns every charge request received, repeats included.
func (f *Fake) Calls() []ChargeRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]ChargeRequest(nil), f.calls...)
}

// Collected returns the number of distinct keys that were collected: money that really moved.
func (f *Fake) Collected() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.settled {
		if r.Status == ChargeSucceeded {
			n++
		}
	}
	return n
}

// Refunds returns the refunds that took effect.
func (f *Fake) Refunds() []RefundRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]RefundRequest(nil), f.refunds...)
}
