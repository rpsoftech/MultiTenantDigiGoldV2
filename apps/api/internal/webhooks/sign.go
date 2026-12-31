// Package webhooks delivers signed events to a tenant's own systems.
//
// A tenant registers HTTPS endpoints. When a tenant visible event type happens (today: event.failed, the notice that
// an event used up its retries) every active endpoint subscribed to it gets one delivery: a POST with a JSON body, an
// HMAC signature over timestamp and body, and the id of the event as an idempotency header. Deliveries are retried
// with a backoff by the event machinery, logged per attempt (status codes only, never response bodies), and end in a
// dead letter state that the owner can see and re-send. See docs/webhooks.md for the receiver side.
package webhooks

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"
)

// Headers of a delivery.
const (
	// HeaderID is the id of the event. It is the same on every try and every re-send of the delivery: a receiver that
	// has seen the id can drop the request.
	HeaderID = "X-Webhook-Id"
	// HeaderDelivery is the id of the delivery row, for support.
	HeaderDelivery = "X-Webhook-Delivery"
	// HeaderEvent is the event type.
	HeaderEvent = "X-Webhook-Event"
	// HeaderTimestamp is the unix time in seconds the request was signed. It is renewed on every try.
	HeaderTimestamp = "X-Webhook-Timestamp"
	// HeaderSignature is "v1=" and the hex HMAC-SHA256 of "<timestamp>.<body>" under the endpoint's signing secret.
	HeaderSignature = "X-Webhook-Signature"
)

// ReplayWindow is how far a timestamp may be from the receiver's clock. A receiver rejects older (and newer)
// requests, so a captured request cannot be replayed later.
const ReplayWindow = 5 * time.Minute

// Secret is a signing secret. Every way of printing or logging it shows "[redacted]"; Reveal gives the value.
type Secret string

const redacted = "[redacted]"

// String implements fmt.Stringer.
func (Secret) String() string { return redacted }

// GoString implements fmt.GoStringer.
func (Secret) GoString() string { return redacted }

// LogValue implements slog.LogValuer.
func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalJSON writes the redaction marker.
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// Reveal returns the secret itself. Use it to sign, and to show a new secret to its owner once.
func (s Secret) Reveal() string { return string(s) }

// Sign returns the signature header value for a body signed at ts (unix seconds).
func Sign(secret string, ts int64, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(strconv.FormatInt(ts, 10)))
	m.Write([]byte{'.'})
	m.Write(body)
	return "v1=" + hex.EncodeToString(m.Sum(nil))
}

// Errors of Verify.
var (
	ErrBadTimestamp = errors.New("webhooks: bad timestamp")
	ErrStale        = errors.New("webhooks: timestamp outside the replay window")
	ErrBadSignature = errors.New("webhooks: signature does not match")
)

// Verify is the receiver's check, for Go receivers and for our tests. timestamp and signature are the header values.
// The signature header may hold several space or comma separated "v1=..." values; one match is enough.
func Verify(secret, timestamp, signature string, body []byte, now time.Time, window time.Duration) error {
	ts, err := strconv.ParseInt(strings.TrimSpace(timestamp), 10, 64)
	if err != nil {
		return ErrBadTimestamp
	}
	if d := now.Sub(time.Unix(ts, 0)); d > window || d < -window {
		return ErrStale
	}
	want := Sign(secret, ts, body)
	for _, got := range strings.FieldsFunc(signature, func(r rune) bool { return r == ',' || r == ' ' }) {
		if hmac.Equal([]byte(got), []byte(want)) {
			return nil
		}
	}
	return ErrBadSignature
}
