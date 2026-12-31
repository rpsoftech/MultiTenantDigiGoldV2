// Package kyc verifies customers through a KYC provider and keeps only masked results.
//
// A customer sends a PAN once. The server holds it in memory for the provider call and never writes it to the
// database, an event, an audit entry or a log: what is stored is a masked form (six X and the last four characters),
// the provider's name and the provider's reference. The PAN holder's name that the provider answers with is compared
// with the customer's profile name and dropped. A customer whose name matches moves to the full KYC tier, which raises
// the per-transaction limit (see pricing.CheckLimits). The customer is told the result by a notification event.
package kyc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"sort"
	"sync"
)

// Verdict is what a provider says about one PAN.
type Verdict string

const (
	// Verified: the provider confirmed the PAN.
	Verified Verdict = "verified"
	// Rejected: the provider refused it for good (invalid PAN, name mismatch, ...). The customer may try again.
	Rejected Verdict = "rejected"
)

// VerifyRequest asks a provider to verify a PAN. Key is the attempt's uuid. The service asks once per attempt and never
// repeats a call; a provider that supports idempotency may use Key for that (Setu's PAN API has no such header, so Setu
// ignores it).
type VerifyRequest struct {
	Key string
	// PAN is the full number. It lives in memory only; String, GoString and LogValue hide it so a stray log line or
	// error message cannot print it.
	PAN string
	// CustomerName is the name on the customer's profile, for a provider that matches names itself. Setu takes none;
	// Fake answers with it. String, GoString and LogValue hide it too.
	CustomerName string
}

// String hides the number.
func (r VerifyRequest) String() string { return "kyc.VerifyRequest{key=" + r.Key + ", pan=<hidden>}" }

// GoString hides the number for %#v.
func (r VerifyRequest) GoString() string { return r.String() }

// LogValue hides the number for slog.
func (r VerifyRequest) LogValue() slog.Value { return slog.StringValue(r.String()) }

// Result is the provider's answer. ProviderRef is the provider's own id for the check (required when verified).
// FailureCode is a short machine code such as "invalid_pan", never free text. AadhaarLast4 is set only when the
// provider learned it; the provider returns four digits, never the full number.
//
// HolderName is the name of the PAN holder. It is compared with the customer's name (NameMatches) and dropped: it is
// never stored, returned or logged. A verified answer without it verifies nobody.
type Result struct {
	Verdict      Verdict
	ProviderRef  string
	AadhaarLast4 string
	FailureCode  string
	HolderName   string
}

// String hides the holder's name.
func (r Result) String() string {
	return "kyc.Result{verdict=" + string(r.Verdict) + ", ref=" + r.ProviderRef + ", code=" + r.FailureCode + ", holder=<hidden>}"
}

// GoString hides the holder's name for %#v.
func (r Result) GoString() string { return r.String() }

// LogValue hides the holder's name for slog.
func (r Result) LogValue() slog.Value { return slog.StringValue(r.String()) }

// Verifier checks a PAN with a KYC provider. A returned error means the provider could not be reached or answered
// nonsense: that is no verdict on the customer. A refusal is a Rejected result, not an error. An error must never
// contain the PAN or the provider's response body.
type Verifier interface {
	Name() string
	VerifyPAN(ctx context.Context, req VerifyRequest) (Result, error)
}

var providerName = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// ErrUnknownProvider is returned for a provider name nobody registered.
var ErrUnknownProvider = errors.New("kyc: unknown provider")

// Registry holds the verifiers by provider name.
type Registry struct {
	mu   sync.RWMutex
	byID map[string]Verifier
}

// NewRegistry returns an empty registry.
func NewRegistry() *Registry { return &Registry{byID: map[string]Verifier{}} }

// Register adds a verifier under its name. A bad or repeated name is an error.
func (r *Registry) Register(v Verifier) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := v.Name()
	if !providerName.MatchString(n) {
		return fmt.Errorf("kyc: provider name %q must be lowercase letters, digits and underscores", n)
	}
	if _, dup := r.byID[n]; dup {
		return fmt.Errorf("kyc: provider %q registered twice", n)
	}
	r.byID[n] = v
	return nil
}

// Get returns the verifier with the name.
func (r *Registry) Get(name string) (Verifier, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.byID[name]
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownProvider, name)
	}
	return v, nil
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
	return "verification_failed"
}

var panFormat = regexp.MustCompile(`^[A-Z]{5}[0-9]{4}[A-Z]$`)

// ValidPAN reports whether s has the shape of a PAN (five letters, four digits, a letter).
func ValidPAN(s string) bool { return panFormat.MatchString(s) }

// MaskPAN keeps the last four characters: ABCDE1234F becomes XXXXXX234F. It returns "" for anything that is not a PAN.
func MaskPAN(pan string) string {
	if !ValidPAN(pan) {
		return ""
	}
	return "XXXXXX" + pan[6:]
}
