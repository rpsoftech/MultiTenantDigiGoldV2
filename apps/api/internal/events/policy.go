package events

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events/eventsdb"
)

// Why an event was locked. Stored in events.failure_reason and carried by the event.failed notice.
const (
	// ReasonPermanent: the handler said no retry can help (a bad payload, missing configuration): see Permanent.
	ReasonPermanent = "permanent"
	// ReasonRetriesExhausted: the handler kept failing with retryable errors until the attempt limit.
	ReasonRetriesExhausted = "retries_exhausted"
)

// FailedEventType is the notice saved, in the transaction that locks an event, for every event that fails for good.
// Version 1 of its payload is FailedPayload.
const FailedEventType = "event.failed"

// Policy is how one event type is retried. Register it with the handler. Zero fields mean the consumer defaults.
//
// Error classes: an error wrapped with Permanent locks the event at once (reason "permanent"). Any other error and
// any panic is retryable: the claim is released, the next try is scheduled after the backoff (the recovery job covers
// a process that dies first), and after MaxAttempts the event is locked (reason "retries_exhausted").
type Policy struct {
	// MaxAttempts is how many tries the event gets, the first one included. Zero means the consumer's MaxAttempts.
	MaxAttempts int
	// Backoff is the wait after attempt n (1 for the first failure). Nil means the consumer's backoff. A Backoff set
	// on the Consumer itself overrides every policy; tests use that to run fast.
	Backoff func(attempt int) time.Duration
	// TenantVisible marks events whose failure the tenant should hear about (payment, SIP, KYC, notification). The
	// others are platform only (infrastructure) and go to ops alerts. It travels in the event.failed notice, so a
	// later webhook sender can pick the tenant visible ones.
	TenantVisible bool
}

// ExpBackoff doubles the wait after every failure, from base up to max.
func ExpBackoff(base, max time.Duration) func(int) time.Duration {
	return func(attempt int) time.Duration {
		d := base
		for i := 1; i < attempt && d < max; i++ {
			d *= 2
		}
		return min(d, max)
	}
}

var (
	// PolicyShort is for work that is worthless when late, such as one time code delivery: few tries, short waits.
	PolicyShort = Policy{MaxAttempts: 3, Backoff: ExpBackoff(time.Second, 10*time.Second)}
	// PolicyMoney is for payment and ledger effects, which must not be dropped: many tries, long waits (about three
	// hours in all). Use it with TenantVisible.
	PolicyMoney = Policy{MaxAttempts: 10, Backoff: ExpBackoff(10*time.Second, 15*time.Minute), TenantVisible: true}

	// failedNoticePolicy is the policy of event.failed itself. It never emits another event.failed: a notice that
	// cannot be delivered ends in the plain failed state and an alert log.
	failedNoticePolicy = Policy{MaxAttempts: 3, Backoff: ExpBackoff(time.Second, 10*time.Second)}
)

type effectivePolicy struct {
	maxAttempts   int
	backoff       func(int) time.Duration
	TenantVisible bool
	noNotice      bool
}

// policy resolves the policy of an event type against the consumer defaults.
func (c *Consumer) policy(eventType string) effectivePolicy {
	var p Policy
	if h, ok := c.handler(eventType); ok {
		p = h.Policy
	}
	e := effectivePolicy{maxAttempts: p.MaxAttempts, backoff: p.Backoff, TenantVisible: p.TenantVisible}
	if e.maxAttempts <= 0 {
		e.maxAttempts = c.maxAttempts()
	}
	if c.Backoff != nil || e.backoff == nil {
		e.backoff = c.backoff
	}
	if eventType == FailedEventType {
		e.noNotice = true
		e.TenantVisible = false
	}
	return e
}

// FailedPayload is version 1 of the event.failed payload. It holds only what is safe to show: no payload of the
// original event, no error text (which can quote data), no personal data. TenantID is the public tenant uuid.
type FailedPayload struct {
	EventID       string `json:"event_id"`
	EventType     string `json:"event_type"`
	TenantID      string `json:"tenant_id"`
	Reason        string `json:"reason"`
	Attempts      int    `json:"attempts"`
	FirstFailedAt string `json:"first_failed_at"`
	FailedAt      string `json:"failed_at"`
	TenantVisible bool   `json:"tenant_visible"`
}

// lock moves the event to the failed state and, in the same transaction, saves the event.failed notice (except for
// event.failed itself). The UPDATE decides the winner: only the caller whose update changes the row saves the notice,
// so the notice exists once however many workers fail the same event. It returns the notice to publish after the
// commit, and whether this caller won.
func (c *Consumer) lock(ctx context.Context, ev Event, cause error, reason string, pol effectivePolicy) (*Ref, bool, error) {
	var notice *Ref
	won := false
	err := c.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := eventsdb.New(tx)
		now := c.now()
		row, err := q.MarkEventFailed(ctx, eventsdb.MarkEventFailedParams{
			Now: ptr(now), LastError: ptr(cause.Error()), FailureReason: ptr(reason), Uuid: ev.UUID})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		won = true
		if pol.noNotice {
			return nil
		}
		tenant, err := q.GetTenantUUID(ctx, ev.TenantID)
		if err != nil {
			return fmt.Errorf("tenant of the event: %w", err)
		}
		first := now
		if row.FirstFailedAt != nil {
			first = *row.FirstFailedAt
		}
		ref, err := SaveV(ctx, tx, ev.TenantID, FailedEventType, 1, FailedPayload{
			EventID: ev.UUID, EventType: ev.Type, TenantID: tenant, Reason: reason, Attempts: int(row.Attempts),
			FirstFailedAt: first.UTC().Format(time.RFC3339), FailedAt: now.UTC().Format(time.RFC3339),
			TenantVisible: pol.TenantVisible,
		})
		if err != nil {
			return err
		}
		notice = &ref
		return nil
	})
	return notice, won, err
}

// FailedEvent is one locked event as the operator sees it. It carries no payload.
type FailedEvent struct {
	UUID          string
	TenantID      int64
	Type          string
	Version       int
	Attempts      int
	Reason        string
	LastError     string
	FirstFailedAt time.Time
	FailedAt      time.Time
	Requeued      int
}

// ListFailed returns locked events, newest first, for operators. tenantID 0 lists every tenant. eventType "" lists
// every type. limit is capped at 500 and defaults to 100.
func (c *Consumer) ListFailed(ctx context.Context, tenantID int64, eventType string, limit int) ([]FailedEvent, error) {
	if limit <= 0 {
		limit = 100
	}
	limit = min(limit, 500)
	var rows []eventsdb.ListFailedEventsRow
	err := c.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := eventsdb.New(tx)
		if err := q.SetEventsScan(ctx); err != nil {
			return err
		}
		var err error
		rows, err = q.ListFailedEvents(ctx, eventsdb.ListFailedEventsParams{TenantID: tenantID, EventType: eventType, MaxRows: int32(limit)})
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("events: list failed: %w", err)
	}
	out := make([]FailedEvent, 0, len(rows))
	for _, r := range rows {
		f := FailedEvent{UUID: r.Uuid, TenantID: r.TenantID, Type: r.EventType, Version: int(r.SchemaVersion),
			Attempts: int(r.Attempts), Requeued: int(r.RequeuedCount)}
		if r.FailureReason != nil {
			f.Reason = *r.FailureReason
		}
		if r.LastError != nil {
			f.LastError = *r.LastError
		}
		if r.FirstFailedAt != nil {
			f.FirstFailedAt = *r.FirstFailedAt
		}
		if r.FailedAt != nil {
			f.FailedAt = *r.FailedAt
		}
		out = append(out, f)
	}
	return out, nil
}

// ErrNotFailed is returned by Requeue for an event that is not in the failed state.
var ErrNotFailed = errors.New("events: event is not failed")

// Requeue puts a locked event back to work by hand: fresh attempts, then it is published again. The operator is
// expected to have fixed the cause first; if the handler fails again the event is locked again and a new
// event.failed notice is saved. tenantID is the one ListFailed returned.
func (c *Consumer) Requeue(ctx context.Context, tenantID int64, eventUUID string) error {
	tctx := db.WithTenantID(ctx, tenantID)
	var ref Ref
	err := c.DB.WithTenantTx(tctx, func(ctx context.Context, tx pgx.Tx) error {
		row, err := eventsdb.New(tx).RequeueFailedEvent(ctx, eventsdb.RequeueFailedEventParams{Now: c.now(), Uuid: eventUUID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFailed
		}
		if err != nil {
			return err
		}
		ref = Ref{TenantID: row.TenantID, UUID: row.Uuid}
		return nil
	})
	if err != nil {
		return err
	}
	// A failed publish costs nothing: the event is open again and the recovery job republishes it.
	if err := c.Queue.Push(ctx, ref); err != nil {
		c.Log.WarnContext(ctx, "requeued event publish failed, the recovery job will retry", "event", eventUUID, "error", err)
	}
	return nil
}
