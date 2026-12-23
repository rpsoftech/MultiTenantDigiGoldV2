package notify

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"sync"
	"time"
)

// Channel is the way a message reaches a customer.
type Channel string

const (
	ChannelWhatsApp Channel = "whatsapp"
	ChannelEmail    Channel = "email"
)

// Recipient is where a message goes. A provider uses the field of its channel.
type Recipient struct {
	Phone string // ten digit Indian number, or a full international number
	Email string
}

// Message is one message to one recipient, already rendered from its template.
type Message struct {
	// ID is unique per notification row. A provider that supports it uses it as the idempotency key, so a send that is
	// repeated after a crash does not reach the customer twice.
	ID   string
	Kind string
	To   Recipient
	Content
	// FromName is the shop the message is from. A provider that can set a sender name (email) uses it when the message
	// leaves through an account that is not the shop's own.
	FromName string
	// Receipt is the structured receipt for receipt kinds. Providers do not need it; fakes and audits do.
	Receipt *Receipt
}

// Provider carries messages on one channel. Real providers and fakes both implement it.
type Provider interface {
	// Name is the registry key and is stored on every notification row.
	Name() string
	Channel() Channel
	// Send delivers the message and returns the provider's own message id. An error that wraps ErrPermanent will
	// not succeed on a retry (a bad number, a rejected template); any other error is retried.
	Send(ctx context.Context, m Message) (providerMessageID string, err error)
}

// Status is the delivery state a provider reports.
type Status string

const (
	StatusSent      Status = "sent"
	StatusDelivered Status = "delivered"
	StatusRead      Status = "read"
	StatusFailed    Status = "failed"
)

// StatusUpdate is one delivery report for a message the provider carried.
type StatusUpdate struct {
	ProviderMessageID string
	Status            Status
	Error             string // short reason for StatusFailed, never the message text
	At                time.Time
}

// StatusReceiver is implemented by providers that report delivery status through a callback.
type StatusReceiver interface {
	// ParseStatus checks that the callback really comes from the provider (signature) and returns its reports.
	// A callback that fails the check returns ErrBadSignature.
	ParseStatus(header http.Header, body []byte) ([]StatusUpdate, error)
}

var (
	// ErrPermanent marks a send that no retry can fix.
	ErrPermanent = errors.New("notify: permanent delivery failure")
	// ErrBadSignature is returned by ParseStatus for a callback that is not from the provider.
	ErrBadSignature = errors.New("notify: bad callback signature")
	// ErrUnknownProvider is returned by Registry.Get for a name nobody registered.
	ErrUnknownProvider = errors.New("notify: unknown provider")
)

// Permanent wraps err so errors.Is(err, ErrPermanent) is true.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrPermanent, err)
}

// Registry holds the providers by name. The configuration picks one per channel by name.
type Registry struct {
	mu        sync.RWMutex
	providers map[string]Provider
}

// NewRegistry returns a registry holding the given providers.
func NewRegistry(ps ...Provider) *Registry {
	r := &Registry{providers: map[string]Provider{}}
	for _, p := range ps {
		r.Register(p)
	}
	return r
}

// Register adds a provider. A second provider with the same name is a programming error.
func (r *Registry) Register(p Provider) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if p.Name() == "" {
		panic("notify: provider without a name")
	}
	if _, dup := r.providers[p.Name()]; dup {
		panic("notify: duplicate provider " + p.Name())
	}
	r.providers[p.Name()] = p
}

// Get returns the provider with the name.
func (r *Registry) Get(name string) (Provider, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	p, ok := r.providers[name]
	if !ok {
		return nil, fmt.Errorf("%w %q (known: %v)", ErrUnknownProvider, name, r.namesLocked())
	}
	return p, nil
}

// For returns the provider with the name and checks that it serves the channel.
func (r *Registry) For(name string, ch Channel) (Provider, error) {
	p, err := r.Get(name)
	if err != nil {
		return nil, err
	}
	if p.Channel() != ch {
		return nil, fmt.Errorf("notify: provider %q serves %s, not %s", name, p.Channel(), ch)
	}
	return p, nil
}

// Names lists the registered names, sorted.
func (r *Registry) Names() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.namesLocked()
}

func (r *Registry) namesLocked() []string {
	out := make([]string, 0, len(r.providers))
	for n := range r.providers {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// MaskPhone keeps the last four digits: what a log or a row may keep of a number.
func MaskPhone(p string) string { return mask(p) }

// MaskEmail keeps the first letter of the name and the domain.
func MaskEmail(e string) string {
	at := -1
	for i := range e {
		if e[i] == '@' {
			at = i
		}
	}
	if at < 1 {
		return "****"
	}
	return e[:1] + "***" + e[at:]
}

// ErrUnknownPurpose is returned for a one time code purpose that has no template.
var ErrUnknownPurpose = errors.New("notify: unknown code purpose")

// ErrBadCallback is returned by ParseStatus for a callback with a valid signature but a body it cannot read.
var ErrBadCallback = errors.New("notify: unreadable callback")

// ErrProviderUnavailable marks a send that failed because the provider as a whole cannot carry messages right now
// (for example a gateway whose session is logged out), not because of this message. The delivery layer tries the
// next provider of the channel. It is not permanent: with no other provider the message is retried later.
var ErrProviderUnavailable = errors.New("notify: provider unavailable")

// SendWithFailover sends through the first provider and moves to the next one for as long as the answer is
// ErrProviderUnavailable. Any other result, success or failure, ends the walk. It returns the provider that gave
// the final answer, so the caller can record who really carried the message. With no providers it returns
// ErrProviderUnavailable.
func SendWithFailover(ctx context.Context, providers []Provider, m Message) (Provider, string, error) {
	err := ErrProviderUnavailable
	var last Provider
	for _, p := range providers {
		last = p
		var id string
		id, err = p.Send(ctx, m)
		if !errors.Is(err, ErrProviderUnavailable) {
			return p, id, err
		}
	}
	return last, "", err
}
