// Package otpdelivery gets one time codes to customers without sending anything inside a request.
//
// A request makes the code, holds it in Redis under a unique challenge id with a short expiry (Hold), and saves an
// event that carries only that id in the same transaction as the change (Enqueue). After the commit the event is
// published (Publish). The consumer reads the code from Redis, sends it through notify.Sender, and deletes it.
// The database keeps only a keyed hash of the code, the event keeps only the challenge id.
package otpdelivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify/sendlimit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/otpdelivery/otpdeliverydb"
)

// Event types, one per purpose. The payload of each is {"challenge_id": "<uuid>"} and nothing else.
const (
	TypeLogin         = "otp.login"
	TypeCounterCredit = "otp.counter_credit"
	TypeWithdrawal    = "otp.withdrawal"

	TypeCounterCustomer = "otp.counter_customer"
)

// ErrHold is returned when the code cannot be held, for example while Redis is down. The request must fail:
// without a held code there is nothing to deliver.
var ErrHold = errors.New("otpdelivery: could not hold the code for delivery")

// EventType returns the event type of a purpose.
func EventType(p notify.Purpose) (string, error) {
	switch p {
	case notify.PurposeLogin:
		return TypeLogin, nil
	case notify.PurposeCounterCredit:
		return TypeCounterCredit, nil
	case notify.PurposeWithdrawal:
		return TypeWithdrawal, nil
	case notify.PurposeCounterCustomer:
		return TypeCounterCustomer, nil
	}
	return "", fmt.Errorf("otpdelivery: unknown purpose %q", p)
}

// Payload is the whole event payload.
type Payload struct {
	ChallengeID string `json:"challenge_id"`
}

// Challenge is one code on its way to a customer.
type Challenge struct {
	ID      string // unique, a UUID: make it with NewID
	Phone   string
	Code    string
	Purpose notify.Purpose
}

// NewID returns a fresh challenge id.
func NewID() string { return uuid.NewString() }

// Store holds codes in Redis until they are delivered or expire.
type Store struct {
	Client redis.Cmdable
	// Prefix is put before every key. Tests give each world its own.
	Prefix string
}

type held struct {
	Phone   string         `json:"phone"`
	Code    string         `json:"code"`
	Purpose notify.Purpose `json:"purpose"`
}

func (s Store) key(id string) string { return s.Prefix + "otp:challenge:" + id }

// Put holds the code for ttl. A non positive ttl is raised to one second.
func (s Store) Put(ctx context.Context, c Challenge, ttl time.Duration) error {
	if _, err := uuid.Parse(c.ID); err != nil {
		return fmt.Errorf("otpdelivery: challenge id: %w", err)
	}
	if ttl < time.Second {
		ttl = time.Second
	}
	raw, err := json.Marshal(held{Phone: c.Phone, Code: c.Code, Purpose: c.Purpose})
	if err != nil {
		return err
	}
	return s.Client.Set(ctx, s.key(c.ID), raw, ttl).Err()
}

// Get reads a held code. ok is false when it was delivered already or has expired.
func (s Store) Get(ctx context.Context, id string) (Challenge, bool, error) {
	raw, err := s.Client.Get(ctx, s.key(id)).Bytes()
	if errors.Is(err, redis.Nil) {
		return Challenge{}, false, nil
	}
	if err != nil {
		return Challenge{}, false, err
	}
	var h held
	if err := json.Unmarshal(raw, &h); err != nil {
		return Challenge{}, false, fmt.Errorf("otpdelivery: stored challenge: %w", err)
	}
	return Challenge{ID: id, Phone: h.Phone, Code: h.Code, Purpose: h.Purpose}, true, nil
}

// Delete removes a held code.
func (s Store) Delete(ctx context.Context, id string) error {
	return s.Client.Del(ctx, s.key(id)).Err()
}

// Dispatcher is what the request side uses.
type Dispatcher struct {
	Store Store
	Bus   *events.Bus
}

// Hold puts the code in Redis. Call it before the transaction, so the event never outruns the code.
func (d *Dispatcher) Hold(ctx context.Context, c Challenge, ttl time.Duration) error {
	if err := d.Store.Put(ctx, c, ttl); err != nil {
		return fmt.Errorf("%w: %v", ErrHold, err)
	}
	return nil
}

// Enqueue saves the delivery event in the caller's transaction. The event carries only the challenge id.
func (d *Dispatcher) Enqueue(ctx context.Context, tx pgx.Tx, tenantID int64, p notify.Purpose, challengeID string) (events.Ref, error) {
	t, err := EventType(p)
	if err != nil {
		return events.Ref{}, err
	}
	return events.Save(ctx, tx, tenantID, t, Payload{ChallengeID: challengeID})
}

// Publish queues the saved events after the transaction committed.
func (d *Dispatcher) Publish(ctx context.Context, refs ...events.Ref) {
	_ = d.Bus.Publish(ctx, refs...) // logged by the bus; the recovery job covers a failure
}

// Drop removes a held code that no event will ever deliver, for example after a rate limit refusal.
func (d *Dispatcher) Drop(ctx context.Context, challengeID string) {
	_ = d.Store.Delete(context.WithoutCancel(ctx), challengeID) // it expires on its own if this fails
}

// Option changes how codes are delivered.
type Option func(*handler)

// WithLimits caps the codes each tenant sends.
func WithLimits(l *sendlimit.Limiter) Option { return func(h *handler) { h.limits = l } }

// Register adds the delivery handlers to the consumer.
func Register(c *events.Consumer, sender notify.Sender, store Store, pool *db.Pool, log *slog.Logger, opts ...Option) {
	for _, p := range []notify.Purpose{notify.PurposeLogin, notify.PurposeCounterCredit, notify.PurposeWithdrawal, notify.PurposeCounterCustomer} {
		t, _ := EventType(p)
		h := &handler{purpose: p, sender: sender, store: store, pool: pool, log: log}
		for _, o := range opts {
			o(h)
		}
		c.Handle(t, events.Handler{Run: h.run, Failed: h.failed, Policy: events.PolicyShort}) // platform only: a late code is worthless
	}
}

type handler struct {
	purpose notify.Purpose
	sender  notify.Sender
	store   Store
	pool    *db.Pool
	log     *slog.Logger
	limits  *sendlimit.Limiter
}

func payloadOf(ev events.Event) (Payload, error) {
	var p Payload
	if err := json.Unmarshal(ev.Payload, &p); err != nil {
		return p, events.Permanent(fmt.Errorf("otpdelivery: bad payload: %w", err))
	}
	if _, err := uuid.Parse(p.ChallengeID); err != nil {
		return p, events.Permanent(fmt.Errorf("otpdelivery: bad challenge id: %w", err))
	}
	return p, nil
}

// run sends the held code and deletes it. A second delivery of the same event finds no code and does nothing, so
// the customer is not messaged twice by a duplicate. After a crash between the send and the delete the code is
// still there and goes out once more: at least once.
func (h *handler) run(ctx context.Context, ev events.Event) error {
	p, err := payloadOf(ev)
	if err != nil {
		return err
	}
	c, ok, err := h.store.Get(ctx, p.ChallengeID)
	if err != nil {
		return fmt.Errorf("otpdelivery: read code: %w", err)
	}
	if !ok {
		h.log.InfoContext(ctx, "otp already delivered or expired, nothing to send", "event", ev.UUID, "challenge", p.ChallengeID)
		return nil
	}
	send, err := h.allow(ctx, ev)
	if err != nil {
		return err
	}
	if !send {
		// Over the limit: undo what waited for the code now. Not an event failure, which would alert for every code.
		return h.failed(ctx, ev, sendlimit.ErrLimited)
	}
	if err := h.sender.SendOTP(ctx, c.Phone, h.purpose, c.Code); err != nil {
		return fmt.Errorf("otpdelivery: send: %w", err)
	}
	if err := h.store.Delete(ctx, p.ChallengeID); err != nil {
		// Sent. The code expires by itself; do not fail the event and send again.
		h.log.WarnContext(ctx, "could not delete a delivered code, it will expire", "event", ev.UUID, "error", err)
	}
	return nil
}

// allow counts the code against the tenant's limit. The first code over it in an hour writes an audit row and an
// ALERT line; the codes that a transaction needs are still sent.
func (h *handler) allow(ctx context.Context, ev events.Event) (bool, error) {
	kind := ev.Type // the event types of codes are the message kinds
	d, err := h.limits.Take(ctx, ev.TenantID, kind, notify.ChannelWhatsApp, ev.UUID)
	if err != nil {
		h.log.WarnContext(ctx, "send limit not checked, the code is sent", "event", ev.UUID, "error", err)
	}
	if !d.Alert {
		return d.Send, nil
	}
	h.log.ErrorContext(ctx, "ALERT notification send limit reached", "tenant", ev.TenantID, "kind", kind,
		"channel", string(notify.ChannelWhatsApp), "limit", d.Max, "sent_anyway", d.Send)
	err = h.pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		detail, _ := json.Marshal(map[string]any{"event": ev.UUID, "kind": kind, "limit": d.Max, "sent_anyway": d.Send})
		entity := "event"
		return otpdeliverydb.New(tx).InsertDeliveryAudit(ctx, otpdeliverydb.InsertDeliveryAuditParams{
			TenantID: &ev.TenantID, Action: "notification_limit_reached", Entity: &entity, Detail: detail})
	})
	if err != nil {
		if rerr := h.limits.Rearm(context.WithoutCancel(ctx), ev.TenantID, kind, notify.ChannelWhatsApp); rerr != nil {
			h.log.WarnContext(ctx, "send limit alert not recorded", "event", ev.UUID, "error", rerr)
		}
		return false, fmt.Errorf("otpdelivery: record limit: %w", err)
	}
	return d.Send, nil
}

// failed runs after the last try, or at once for a code over the limit. The code never reached the customer, so what waited for it is undone.
func (h *handler) failed(ctx context.Context, ev events.Event, _ error) error {
	p, err := payloadOf(ev)
	if err != nil {
		return nil
	}
	_ = h.store.Delete(ctx, p.ChallengeID)
	if h.purpose == notify.PurposeCounterCustomer {
		// Nobody has the code, so what waits for it is dropped.
		if err := h.store.DeletePending(ctx, ev.TenantID, p.ChallengeID); err != nil {
			return err
		}
	}
	return h.pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := otpdeliverydb.New(tx)
		var action string
		switch h.purpose {
		case notify.PurposeLogin:
			// Drop the challenge so the resend cooldown does not hold the customer out.
			if _, err := q.DeleteLoginChallenge(ctx, otpdeliverydb.DeleteLoginChallengeParams{TenantID: ev.TenantID, Uuid: p.ChallengeID}); err != nil {
				return err
			}
			action = "customer_otp_send_failed"
		case notify.PurposeCounterCredit:
			// The customer never got the code: cancel, so the request cannot linger.
			if _, err := q.CancelCounterCredit(ctx, otpdeliverydb.CancelCounterCreditParams{TenantID: ev.TenantID, Uuid: p.ChallengeID}); err != nil {
				return err
			}
			action = "counter_credit_send_failed"
		case notify.PurposeCounterCustomer:
			action = "counter_customer_send_failed"
		default:
			// The customer has the code in the response that created the request. Only record the failure. (A code
			// issued when a fraud hold was lifted has no such response: the customer has to ask again.)
			action = "withdrawal_code_send_failed"
		}
		detail, _ := json.Marshal(map[string]any{"event": ev.UUID, "challenge": p.ChallengeID})
		entity := "event"
		return q.InsertDeliveryAudit(ctx, otpdeliverydb.InsertDeliveryAuditParams{
			TenantID: &ev.TenantID, Action: action, Entity: &entity, Detail: detail})
	})
}
