package kyc

import (
	"context"
	"fmt"
	"sync"
)

// Fake is a Verifier for tests. It answers from a script, remembers the first answer for every key like a real
// provider should, and counts the calls. It keeps the PANs it was asked about so a test can prove they never reached
// storage or logs. Safe for concurrent use.
type Fake struct {
	mu sync.Mutex
	// ProviderName is returned by Name. Empty means "fake".
	ProviderName string
	// Script gives the answer for a request that has no settled answer yet. Nil verifies every PAN.
	Script func(req VerifyRequest, call int) (Result, error)
	// Nameless makes a verified answer carry no holder name. Without it, a verified answer that names nobody is given
	// the customer's own name.
	Nameless bool

	settled map[string]Result
	asked   []string
	calls   int
}

// Name implements Verifier.
func (f *Fake) Name() string {
	if f.ProviderName != "" {
		return f.ProviderName
	}
	return "fake"
}

// VerifyPAN implements Verifier.
func (f *Fake) VerifyPAN(_ context.Context, req VerifyRequest) (Result, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	f.asked = append(f.asked, req.PAN)
	if res, ok := f.settled[req.Key]; ok {
		return res, nil
	}
	res := Result{Verdict: Verified}
	if f.Script != nil {
		var err error
		if res, err = f.Script(req, f.calls); err != nil {
			return Result{}, err
		}
	}
	if res.Verdict == Verified && res.ProviderRef == "" {
		res.ProviderRef = fmt.Sprintf("fakekyc_%d", f.calls)
	}
	if res.Verdict == Verified && res.HolderName == "" && !f.Nameless {
		res.HolderName = req.CustomerName
	}
	if f.settled == nil {
		f.settled = map[string]Result{}
	}
	f.settled[req.Key] = res
	return res, nil
}

// Calls is how often the provider was asked.
func (f *Fake) Calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.calls
}

// Asked returns the PANs the provider received, oldest first.
func (f *Fake) Asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.asked...)
}
