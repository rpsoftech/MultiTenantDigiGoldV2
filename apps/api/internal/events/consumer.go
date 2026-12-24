package events

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"runtime/debug"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events/eventsdb"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Handler runs one event type. Run must be idempotent: the same event can arrive twice.
type Handler struct {
	Run func(ctx context.Context, ev Event) error
	// Failed runs once, after the event was marked failed for good (retries used up, or a permanent error).
	// It undoes what the event was meant to finish. It must be idempotent too. Optional.
	Failed func(ctx context.Context, ev Event, cause error) error
	// Policy is the retry policy of this event type. Zero fields mean the consumer defaults.
	Policy Policy
}

type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

// Permanent marks an error as one that no retry can fix: the event is failed at once.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err}
}

// Outcome says what Process did with a ref.
type Outcome int

const (
	// Skipped: nothing to do. Another consumer holds the event, it is done, or it is not due yet.
	Skipped Outcome = iota
	// Done: the handler succeeded and the event is processed.
	Done
	// Retry: the handler failed and the event is scheduled again (see Result.RetryIn).
	Retry
	// Failed: the event is marked failed and the Failed hook ran.
	Failed
)

// Result is the outcome of Process.
type Result struct {
	Outcome Outcome
	RetryIn time.Duration
}

// Consumer claims events and runs their handlers. It runs inside the API process and can run in a separate worker
// the same way: it needs a pool, a queue and the handlers.
type Consumer struct {
	DB    *db.Pool
	Queue Queue
	Log   *slog.Logger

	// Now is the clock. Nil means time.Now.
	Now func() time.Time
	// Workers is how many events are handled at once by Run. Zero means 4.
	Workers int
	// MaxAttempts is how many tries an event gets before it is failed. Zero means 5.
	MaxAttempts int
	// Lease is how long a claim holds the event. A consumer that dies leaves it behind and the event is claimed
	// again afterwards. Zero means two minutes.
	Lease time.Duration
	// Backoff is the wait before the try after attempt n (1 for the first failure). Nil means 2s, 4s, 8s, ...
	// up to five minutes.
	Backoff func(attempt int) time.Duration
	// RecoverEvery is how often the recovery job looks. Zero means 15 seconds.
	RecoverEvery time.Duration
	// RecoverAfter is how old an open event must be before the job republishes it. Zero means one minute.
	RecoverAfter time.Duration
	// RecoverBatch caps one recovery pass. Zero means 200.
	RecoverBatch int

	mu       sync.RWMutex
	handlers map[string]Handler
}

// Handle registers the handler of an event type.
func (c *Consumer) Handle(eventType string, h Handler) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.handlers == nil {
		c.handlers = map[string]Handler{}
	}
	if h.Run == nil {
		panic("events: handler without Run for " + eventType)
	}
	if _, dup := c.handlers[eventType]; dup {
		panic("events: duplicate handler for " + eventType)
	}
	c.handlers[eventType] = h
}

func (c *Consumer) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

func (c *Consumer) maxAttempts() int {
	if c.MaxAttempts > 0 {
		return c.MaxAttempts
	}
	return 5
}

func (c *Consumer) lease() time.Duration {
	if c.Lease > 0 {
		return c.Lease
	}
	return 2 * time.Minute
}

func (c *Consumer) backoff(attempt int) time.Duration {
	if c.Backoff != nil {
		return c.Backoff(attempt)
	}
	d := 2 * time.Second
	for i := 1; i < attempt && d < 5*time.Minute; i++ {
		d *= 2
	}
	return min(d, 5*time.Minute)
}

func (c *Consumer) recoverEvery() time.Duration {
	if c.RecoverEvery > 0 {
		return c.RecoverEvery
	}
	return 15 * time.Second
}

func (c *Consumer) recoverAfter() time.Duration {
	if c.RecoverAfter > 0 {
		return c.RecoverAfter
	}
	return time.Minute
}

func (c *Consumer) recoverBatch() int32 {
	if c.RecoverBatch > 0 {
		return int32(c.RecoverBatch)
	}
	return 200
}

// Process claims one event and runs its handler. Only one caller gets the claim, however many consumers see the
// same ref. An error is returned only for infrastructure trouble (the database); a failing handler is an outcome.
func (c *Consumer) Process(ctx context.Context, ref Ref) (Result, error) {
	// Writes made while handling the event are logged as this job's, with the event as the request.
	// The span does nothing unless telemetry is on. The database and Redis spans of the handler hang under it.
	ctx, span := otel.Tracer("digigold").Start(ctx, "event", trace.WithNewRoot(), trace.WithSpanKind(trace.SpanKindConsumer))
	defer span.End()
	ctx = db.WithActor(ctx, db.Actor{Kind: db.ActorSystem, Ref: "events.consume"})
	ctx = db.WithRequestID(ctx, "event:"+ref.UUID)
	tctx := db.WithTenantID(ctx, ref.TenantID)
	now := c.now()
	lease := now.Add(c.lease())

	var ev Event
	err := c.DB.WithTenantTx(tctx, func(ctx context.Context, tx pgx.Tx) error {
		row, err := eventsdb.New(tx).ClaimEvent(ctx, eventsdb.ClaimEventParams{LeaseUntil: &lease, Uuid: ref.UUID, Now: now})
		if err != nil {
			return err
		}
		ev = Event{UUID: row.Uuid, TenantID: row.TenantID, Type: row.EventType, Version: int(row.SchemaVersion), Payload: row.Payload,
			Attempts: int(row.Attempts), CreatedAt: row.CreatedAt}
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Result{Outcome: Skipped}, nil
	}
	if err != nil {
		return Result{}, fmt.Errorf("events: claim %s: %w", ref.UUID, err)
	}

	// The type is one of the platform's own words. The payload is never recorded.
	span.SetName("event " + ev.Type)
	span.SetAttributes(attribute.String("event.type", ev.Type), attribute.Int("event.attempt", ev.Attempts))

	hctx, cancel := context.WithTimeout(tctx, c.lease())
	runErr := c.run(hctx, ev)
	cancel()
	// The outcome is recorded even when the caller is shutting down.
	rctx := db.WithTenantID(context.WithoutCancel(ctx), ref.TenantID)

	if runErr == nil {
		if err := c.mark(rctx, func(q *eventsdb.Queries) (int64, error) {
			return q.MarkEventProcessed(rctx, eventsdb.MarkEventProcessedParams{Now: ptr(c.now()), Uuid: ev.UUID})
		}); err != nil {
			// The side effect happened. The lease runs out, the event is claimed again and the idempotent handler
			// repeats harmlessly.
			return Result{}, fmt.Errorf("events: mark processed %s: %w", ev.UUID, err)
		}
		return Result{Outcome: Done}, nil
	}

	span.SetStatus(codes.Error, "handler failed") // the error's text may quote data, so it is not recorded

	pol := c.policy(ev.Type)
	var perm permanentError
	isPerm := errors.As(runErr, &perm)
	if isPerm || ev.Attempts >= pol.maxAttempts {
		reason := ReasonRetriesExhausted
		if isPerm {
			reason = ReasonPermanent
		}
		notice, won, err := c.lock(rctx, ev, runErr, reason, pol)
		if err != nil {
			return Result{}, fmt.Errorf("events: lock %s: %w", ev.UUID, err)
		}
		if !won { // another process locked it first and did the work below
			return Result{Outcome: Skipped}, nil
		}
		c.Log.ErrorContext(ctx, "ALERT event failed permanently",
			"event", ev.UUID, "type", ev.Type, "tenant", ev.TenantID, "attempts", ev.Attempts,
			"reason", reason, "tenant_visible", pol.TenantVisible, "error", runErr)
		c.failedHook(rctx, ev, runErr)
		if notice != nil {
			if err := c.Queue.Push(rctx, *notice); err != nil {
				// Saved with the lock. The recovery job republishes it.
				c.Log.WarnContext(ctx, "event.failed publish failed, the recovery job will retry", "event", notice.UUID, "error", err)
			}
		}
		return Result{Outcome: Failed}, nil
	}

	wait := pol.backoff(ev.Attempts)
	next := c.now().Add(wait)
	if err := c.mark(rctx, func(q *eventsdb.Queries) (int64, error) {
		return q.RetryEventLater(rctx, eventsdb.RetryEventLaterParams{NextAttemptAt: next, LastError: ptr(runErr.Error()), Now: ptr(c.now()), Uuid: ev.UUID})
	}); err != nil {
		return Result{}, fmt.Errorf("events: schedule retry %s: %w", ev.UUID, err)
	}
	c.Log.WarnContext(ctx, "event handler failed, will retry",
		"event", ev.UUID, "type", ev.Type, "attempt", ev.Attempts, "retry_in", wait.String(), "error", runErr)
	return Result{Outcome: Retry, RetryIn: wait}, nil
}

func ptr[T any](v T) *T { return &v }

func (c *Consumer) mark(ctx context.Context, f func(q *eventsdb.Queries) (int64, error)) error {
	return c.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := f(eventsdb.New(tx))
		return err
	})
}

func (c *Consumer) handler(t string) (Handler, bool) {
	c.mu.RLock()
	h, ok := c.handlers[t]
	c.mu.RUnlock()
	if !ok && t == FailedEventType {
		// Until a subscriber exists (tenant webhooks, ops tooling) the notice is only logged, so it does not fail
		// for want of a handler.
		return Handler{Run: c.logFailedNotice, Policy: failedNoticePolicy}, true
	}
	return h, ok
}

func (c *Consumer) logFailedNotice(ctx context.Context, ev Event) error {
	c.Log.WarnContext(ctx, "event.failed", "notice", ev.UUID, "payload", string(ev.Payload))
	return nil
}

func (c *Consumer) run(ctx context.Context, ev Event) (err error) {
	h, ok := c.handler(ev.Type)
	if !ok {
		return fmt.Errorf("events: no handler for type %q", ev.Type)
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("events: handler panic: %v", r)
		}
	}()
	return h.Run(ctx, ev)
}

func (c *Consumer) failedHook(ctx context.Context, ev Event, cause error) {
	h, ok := c.handler(ev.Type)
	if !ok || h.Failed == nil {
		return
	}
	defer func() {
		if r := recover(); r != nil {
			c.Log.ErrorContext(ctx, "ALERT failed hook panicked", "event", ev.UUID, "type", ev.Type, "panic", r)
		}
	}()
	if err := h.Failed(ctx, ev, cause); err != nil {
		c.Log.ErrorContext(ctx, "ALERT failed hook did not finish", "event", ev.UUID, "type", ev.Type, "error", err)
	}
}

// Backlog counts the due, open events of every tenant and says how long the longest waiting one has been due, in
// seconds. Events waiting out a retry delay are left out. Telemetry reads it for the outbox backlog metric.
func (c *Consumer) Backlog(ctx context.Context) (int64, float64, error) {
	var row eventsdb.CountOpenEventsRow
	err := c.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := eventsdb.New(tx)
		if err := q.SetEventsScan(ctx); err != nil {
			return err
		}
		var err error
		row, err = q.CountOpenEvents(ctx, c.now())
		return err
	})
	if err != nil {
		return 0, 0, fmt.Errorf("events: backlog: %w", err)
	}
	return row.OpenEvents, float64(row.OldestSeconds), nil
}

// Recover republishes open events that are older than RecoverAfter, due, and not held by a live claim. It covers a
// crash between commit and publish, a Redis that was down, a lost message and a consumer that died mid event.
// It returns how many events it queued.
func (c *Consumer) Recover(ctx context.Context) (int, error) {
	now := c.now()
	var rows []eventsdb.ListStaleEventsRow
	err := c.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := eventsdb.New(tx)
		if err := q.SetEventsScan(ctx); err != nil {
			return err
		}
		var err error
		rows, err = q.ListStaleEvents(ctx, eventsdb.ListStaleEventsParams{
			OlderThan: now.Add(-c.recoverAfter()), Now: now, MaxRows: c.recoverBatch()})
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("events: recovery scan: %w", err)
	}
	n := 0
	for _, r := range rows {
		if err := c.Queue.Push(ctx, Ref{TenantID: r.TenantID, UUID: r.Uuid}); err != nil {
			return n, fmt.Errorf("events: recovery publish: %w", err)
		}
		n++
	}
	if n > 0 {
		c.Log.InfoContext(ctx, "recovery job republished open events", "count", n)
	}
	return n, nil
}

// Drain processes every ref waiting in the queue, without blocking, and returns how many it handled. Tests and
// one shot tools use it; Run does the same continuously.
func (c *Consumer) Drain(ctx context.Context) (int, error) {
	n := 0
	for {
		ref, ok, err := c.Queue.Pop(ctx, 0)
		if err != nil {
			return n, err
		}
		if !ok {
			return n, nil
		}
		if _, err := c.Process(ctx, ref); err != nil {
			return n, err
		}
		n++
	}
}

// Run consumes the queue and runs the recovery job until ctx ends, then waits for the events in hand.
// A Redis outage only pauses it.
func (c *Consumer) Run(ctx context.Context) error {
	workers := c.Workers
	if workers <= 0 {
		workers = 4
	}
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.supervise(ctx, "event worker", c.work)
		}()
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		c.supervise(ctx, "event recovery", c.recoverLoop)
	}()
	<-ctx.Done()
	wg.Wait()
	return nil
}

// supervise runs f until ctx ends. A panic is logged as an alert and f is started again after a second, so one bad
// event or a nil pointer cannot silence the consumer or take the process down.
func (c *Consumer) supervise(ctx context.Context, name string, f func(context.Context)) {
	for ctx.Err() == nil {
		func() {
			defer func() {
				if r := recover(); r != nil {
					c.Log.ErrorContext(ctx, "ALERT "+name+" panicked, restarting", "panic", r, "stack", string(debug.Stack()))
				}
			}()
			f(ctx)
		}()
		sleep(ctx, time.Second)
	}
}

func (c *Consumer) work(ctx context.Context) {
	var lastLog time.Time
	for ctx.Err() == nil {
		ref, ok, err := c.Queue.Pop(ctx, time.Second)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			if time.Since(lastLog) > 30*time.Second {
				c.Log.ErrorContext(ctx, "event queue unavailable, waiting", "error", err)
				lastLog = time.Now()
			}
			sleep(ctx, time.Second)
			continue
		}
		if !ok {
			continue
		}
		res, err := c.Process(ctx, ref)
		if err != nil {
			c.Log.ErrorContext(ctx, "event processing error", "event", ref.UUID, "error", err)
			continue
		}
		if res.Outcome == Retry {
			// Wake the event up again when it is due. If this process dies first, the recovery job does it.
			// The timer is dropped when the consumer stops: the queue may already be closed, and the recovery job of
			// the next consumer finds the event.
			go func() {
				t := time.NewTimer(res.RetryIn)
				defer t.Stop()
				select {
				case <-ctx.Done():
				case <-t.C:
					pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
					defer cancel()
					_ = c.Queue.Push(pctx, ref)
				}
			}()
		}
	}
}

func (c *Consumer) recoverLoop(ctx context.Context) {
	t := time.NewTicker(c.recoverEvery())
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if _, err := c.Recover(ctx); err != nil && ctx.Err() == nil {
				c.Log.ErrorContext(ctx, "event recovery failed", "error", err)
			}
		}
	}
}

func sleep(ctx context.Context, d time.Duration) {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
