package events_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/eventstest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

type rig struct {
	d    *testutil.DB
	w    *eventstest.World
	a, b testutil.Tenant
}

func newRig(t *testing.T) *rig {
	t.Helper()
	d := testutil.NewDB(t)
	r := &rig{d: d, a: d.SeedTenant(t, "Shop A", "a.test", "active"), b: d.SeedTenant(t, "Shop B", "b.test", "active")}
	r.w = eventstest.New(t, d.App, d.Admin, &notify.Recorder{})
	return r
}

func (r *rig) ctx(tn testutil.Tenant) context.Context {
	return db.WithTenantID(context.Background(), tn.ID)
}

var errRollback = errors.New("rollback on purpose")

// save writes an event the way a service does: inside the transaction of a change. commit false rolls it back.
func (r *rig) save(t *testing.T, tn testutil.Tenant, typ string, payload any, commit bool) events.Ref {
	t.Helper()
	var ref events.Ref
	err := r.d.App.WithTenantTx(r.ctx(tn), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if ref, err = events.Save(ctx, tx, tn.ID, typ, payload); err != nil {
			return err
		}
		if !commit {
			return errRollback
		}
		return nil
	})
	if commit && err != nil || !commit && !errors.Is(err, errRollback) {
		t.Fatalf("save: %v", err)
	}
	return ref
}

func (r *rig) row(t *testing.T, uuid string) (attempts int, processed, failed bool, lastErr string) {
	t.Helper()
	var p, f *time.Time
	var le *string
	if err := r.d.Admin.QueryRow(context.Background(),
		`SELECT attempts, processed_at, failed_at, last_error FROM events WHERE uuid = $1::uuid`, uuid).Scan(&attempts, &p, &f, &le); err != nil {
		t.Fatalf("event row: %v", err)
	}
	if le != nil {
		lastErr = *le
	}
	return attempts, p != nil, f != nil, lastErr
}

func (r *rig) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := r.d.Admin.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// counter is a handler that counts its runs per event.
type counter struct {
	mu   sync.Mutex
	runs map[string]int
}

func newCounter() *counter { return &counter{runs: map[string]int{}} }

func (c *counter) run(_ context.Context, ev events.Event) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.runs[ev.UUID]++
	return nil
}

func (c *counter) times(uuid string) int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.runs[uuid]
}

func (c *counter) total() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := 0
	for _, v := range c.runs {
		n += v
	}
	return n
}

// ---------------------------------------------------------------- the outbox

func TestSaveCommitsAndRollsBackWithTheChange(t *testing.T) {
	r := newRig(t)
	r.save(t, r.a, "test.noop", map[string]any{"thing_id": "abc"}, false)
	if n := r.count(t, `SELECT count(*) FROM events`); n != 0 {
		t.Fatalf("a rolled back change left %d events", n)
	}
	ref := r.save(t, r.a, "test.noop", map[string]any{"thing_id": "abc"}, true)
	if n := r.count(t, `SELECT count(*) FROM events WHERE uuid = $1::uuid AND tenant_id = $2 AND event_type = 'test.noop'`, ref.UUID, r.a.ID); n != 1 {
		t.Fatalf("committed event rows = %d", n)
	}
	// A new event is open: not processed, not failed, no attempts, and not yet on the queue.
	if at, p, f, _ := r.row(t, ref.UUID); at != 0 || p || f {
		t.Fatalf("new event state attempts=%d processed=%v failed=%v", at, p, f)
	}
}

func TestSaveRefusesSecretsAndNonObjects(t *testing.T) {
	r := newRig(t)
	bad := []any{
		map[string]any{"otp": "123456"},
		map[string]any{"code": "123456"},
		map[string]any{"login_token": "x"},
		map[string]any{"Password": "x"},
		map[string]any{"client_secret": "x"},
		map[string]any{"aadhaar_number": "x"},
		map[string]any{"nested": map[string]any{"deep": []any{map[string]any{"refresh_token": "x"}}}},
	}
	for i, p := range bad {
		err := r.d.App.WithTenantTx(r.ctx(r.a), func(ctx context.Context, tx pgx.Tx) error {
			_, err := events.Save(ctx, tx, r.a.ID, "test.noop", p)
			return err
		})
		if !errors.Is(err, events.ErrSecretInPayload) {
			t.Errorf("payload %d accepted: %v", i, err)
		}
	}
	for _, p := range []any{"text", 7, []string{"a"}, nil} {
		err := r.d.App.WithTenantTx(r.ctx(r.a), func(ctx context.Context, tx pgx.Tx) error {
			_, err := events.Save(ctx, tx, r.a.ID, "test.noop", p)
			return err
		})
		if err == nil {
			t.Errorf("non object payload %v accepted", p)
		}
	}
	if n := r.count(t, `SELECT count(*) FROM events`); n != 0 {
		t.Fatalf("%d events stored from refused payloads", n)
	}
}

func TestEventsAreTenantIsolated(t *testing.T) {
	r := newRig(t)
	h := newCounter()
	r.w.Consumer.Handle("test.count", events.Handler{Run: h.run})
	ref := r.save(t, r.a, "test.count", map[string]any{}, true)

	// Tenant B cannot see tenant A's event, and cannot claim it by pretending the ref is its own.
	var seen int
	err := r.d.App.WithTenantTx(r.ctx(r.b), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM events`).Scan(&seen)
	})
	if err != nil || seen != 0 {
		t.Fatalf("tenant B sees %d events (%v)", seen, err)
	}
	res, err := r.w.Consumer.Process(context.Background(), events.Ref{TenantID: r.b.ID, UUID: ref.UUID})
	if err != nil || res.Outcome != events.Skipped || h.total() != 0 {
		t.Fatalf("cross tenant claim: %+v %v runs=%d", res, err, h.total())
	}
	// No tenant at all sees nothing either.
	var none int
	if err := r.d.App.WithTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM events`).Scan(&none)
	}); err != nil || none != 0 {
		t.Fatalf("no tenant sees %d events (%v)", none, err)
	}
	// The real owner of the ref gets it.
	if res, _ := r.w.Consumer.Process(context.Background(), ref); res.Outcome != events.Done {
		t.Fatalf("owner outcome %v", res.Outcome)
	}
}

// ---------------------------------------------------------------- publish and recovery

func TestCrashBetweenCommitAndPublishIsRecovered(t *testing.T) {
	r := newRig(t)
	h := newCounter()
	r.w.Consumer.Handle("test.count", events.Handler{Run: h.run})
	ref := r.save(t, r.a, "test.count", map[string]any{}, true)
	// The process died here: committed, never published. Nothing is on the queue.
	if n, err := r.w.Consumer.Drain(context.Background()); err != nil || n != 0 || h.total() != 0 {
		t.Fatalf("drain found %d (%v), handler ran %d", n, err, h.total())
	}
	// A new process starts and its recovery job finds the event.
	if n, err := r.w.Consumer.Recover(context.Background()); err != nil || n != 1 {
		t.Fatalf("recover queued %d (%v)", n, err)
	}
	if _, err := r.w.Consumer.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.times(ref.UUID) != 1 {
		t.Fatalf("handler ran %d times", h.times(ref.UUID))
	}
	if _, p, _, _ := r.row(t, ref.UUID); !p {
		t.Fatal("event not marked processed")
	}
	// Once processed, recovery has nothing left to do.
	if n, _ := r.w.Consumer.Recover(context.Background()); n != 0 {
		t.Fatalf("recovery requeued %d processed events", n)
	}
}

func TestRecoveryWaitsAboutAMinute(t *testing.T) {
	r := newRig(t)
	r.w.Consumer.RecoverAfter = 0 // the default: one minute
	h := newCounter()
	r.w.Consumer.Handle("test.count", events.Handler{Run: h.run})
	r.save(t, r.a, "test.count", map[string]any{}, true)
	ctx := context.Background()
	if n, _ := r.w.Consumer.Recover(ctx); n != 0 {
		t.Fatalf("a fresh event was republished (%d)", n)
	}
	r.w.Consumer.Now = func() time.Time { return time.Now().Add(59 * time.Second) }
	if n, _ := r.w.Consumer.Recover(ctx); n != 0 {
		t.Fatalf("an event under a minute old was republished (%d)", n)
	}
	r.w.Consumer.Now = func() time.Time { return time.Now().Add(61 * time.Second) }
	if n, _ := r.w.Consumer.Recover(ctx); n != 1 {
		t.Fatalf("an event over a minute old was not republished (%d)", n)
	}
}

func TestRecoveryCoversEveryTenant(t *testing.T) {
	r := newRig(t)
	h := newCounter()
	r.w.Consumer.Handle("test.count", events.Handler{Run: h.run})
	a := r.save(t, r.a, "test.count", map[string]any{}, true)
	b := r.save(t, r.b, "test.count", map[string]any{}, true)
	if n, err := r.w.Consumer.Recover(context.Background()); err != nil || n != 2 {
		t.Fatalf("recover queued %d (%v)", n, err)
	}
	if _, err := r.w.Consumer.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.times(a.UUID) != 1 || h.times(b.UUID) != 1 {
		t.Fatalf("runs a=%d b=%d", h.times(a.UUID), h.times(b.UUID))
	}
}

func TestRecoveryScanPolicyIsNotOpenWithoutTheSwitch(t *testing.T) {
	r := newRig(t)
	r.save(t, r.a, "test.noop", map[string]any{}, true)
	var n int
	if err := r.d.App.WithTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM events`).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("without app.events_scan the table shows %d rows (%v)", n, err)
	}
}

// ---------------------------------------------------------------- delivery guarantees

func TestDuplicateDeliveryRunsTheHandlerOnce(t *testing.T) {
	r := newRig(t)
	h := newCounter()
	r.w.Consumer.Handle("test.count", events.Handler{Run: h.run})
	ref := r.save(t, r.a, "test.count", map[string]any{}, true)
	for i := 0; i < 4; i++ { // the same message published again and again
		r.w.Bus.Publish(context.Background(), ref)
	}
	if _, err := r.w.Consumer.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.times(ref.UUID) != 1 {
		t.Fatalf("handler ran %d times for one event", h.times(ref.UUID))
	}
	if at, p, _, _ := r.row(t, ref.UUID); !p || at != 1 {
		t.Fatalf("attempts=%d processed=%v", at, p)
	}
}

func TestTwoConsumersRacingHandleEachEventOnce(t *testing.T) {
	r := newRig(t)
	h := newCounter()
	// The handler is slow enough that a second claim would overlap the first if it were possible.
	slow := func(ctx context.Context, ev events.Event) error {
		time.Sleep(5 * time.Millisecond)
		return h.run(ctx, ev)
	}
	const n = 40
	var refs []events.Ref
	for i := 0; i < n; i++ {
		tn := r.a
		if i%2 == 1 {
			tn = r.b
		}
		refs = append(refs, r.save(t, tn, "test.count", map[string]any{"n": i}, true))
	}
	mk := func() *events.Consumer {
		c := &events.Consumer{DB: r.d.App, Queue: r.w.Queue, Log: eventstest.Quiet}
		c.Handle("test.count", events.Handler{Run: slow})
		return c
	}
	c1, c2 := mk(), mk()
	start := make(chan struct{})
	var wg sync.WaitGroup
	var outcomes [2][4]atomic.Int32
	for i, c := range []*events.Consumer{c1, c2} {
		for k := 0; k < 4; k++ { // each consumer has several workers, all fed the same refs
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				for _, ref := range refs {
					res, err := c.Process(context.Background(), ref)
					if err != nil {
						t.Errorf("process: %v", err)
						return
					}
					outcomes[i][res.Outcome].Add(1)
				}
			}()
		}
	}
	close(start)
	wg.Wait()
	for _, ref := range refs {
		if got := h.times(ref.UUID); got != 1 {
			t.Fatalf("event %s handled %d times", ref.UUID, got)
		}
		if at, p, _, _ := r.row(t, ref.UUID); !p || at != 1 {
			t.Fatalf("event %s attempts=%d processed=%v", ref.UUID, at, p)
		}
	}
	var done int32
	for i := range outcomes {
		done += outcomes[i][events.Done].Load()
	}
	if done != n {
		t.Fatalf("%d claims won for %d events", done, n)
	}
}

func TestCrashedConsumerLeaseExpiresAndEventIsClaimedAgain(t *testing.T) {
	r := newRig(t)
	h := newCounter()
	r.w.Consumer.Handle("test.count", events.Handler{Run: h.run})
	ref := r.save(t, r.a, "test.count", map[string]any{}, true)
	// A consumer claims the event and dies before marking it: simulate the claim alone.
	r.w.Consumer.Lease = time.Minute
	if _, err := r.d.Admin.Exec(context.Background(),
		`UPDATE events SET attempts = 1, claimed_until = now() + interval '1 minute' WHERE uuid = $1::uuid`, ref.UUID); err != nil {
		t.Fatal(err)
	}
	if res, _ := r.w.Consumer.Process(context.Background(), ref); res.Outcome != events.Skipped || h.total() != 0 {
		t.Fatalf("a live claim was taken over: %+v", res)
	}
	r.w.Consumer.Now = func() time.Time { return time.Now().Add(2 * time.Minute) }
	if n, _ := r.w.Consumer.Recover(context.Background()); n != 1 {
		t.Fatalf("recovery found %d after the lease ran out", n)
	}
	if _, err := r.w.Consumer.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if h.times(ref.UUID) != 1 {
		t.Fatalf("handler ran %d times", h.times(ref.UUID))
	}
	if at, p, _, _ := r.row(t, ref.UUID); !p || at != 2 {
		t.Fatalf("attempts=%d processed=%v", at, p)
	}
}

// ---------------------------------------------------------------- failures

func captureLog() (*slog.Logger, *bytes.Buffer, *sync.Mutex) {
	var buf bytes.Buffer
	var mu sync.Mutex
	return slog.New(slog.NewTextHandler(&lockedWriter{&buf, &mu}, nil)), &buf, &mu
}

type lockedWriter struct {
	b  *bytes.Buffer
	mu *sync.Mutex
}

func (w *lockedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

func TestHandlerFailureRetriesWithBackoffThenSucceeds(t *testing.T) {
	r := newRig(t)
	r.w.Consumer.Backoff = func(n int) time.Duration { return time.Duration(n) * time.Hour }
	var calls atomic.Int32
	r.w.Consumer.Handle("test.flaky", events.Handler{Run: func(context.Context, events.Event) error {
		if calls.Add(1) < 3 {
			return errors.New("provider down")
		}
		return nil
	}})
	ref := r.save(t, r.a, "test.flaky", map[string]any{}, true)
	ctx := context.Background()

	res, err := r.w.Consumer.Process(ctx, ref)
	if err != nil || res.Outcome != events.Retry || res.RetryIn != time.Hour {
		t.Fatalf("first try: %+v %v", res, err)
	}
	// Not due: a duplicate message or an early recovery must not run it again.
	if res, _ := r.w.Consumer.Process(ctx, ref); res.Outcome != events.Skipped || calls.Load() != 1 {
		t.Fatalf("retried before it was due: %+v calls=%d", res, calls.Load())
	}
	if _, _, _, le := r.row(t, ref.UUID); !strings.Contains(le, "provider down") {
		t.Fatalf("last_error = %q", le)
	}
	// Time passes: the second try fails with a longer wait, the third succeeds.
	clock := time.Now()
	r.w.Consumer.Now = func() time.Time { return clock }
	clock = clock.Add(90 * time.Minute)
	res, _ = r.w.Consumer.Process(ctx, ref)
	if res.Outcome != events.Retry || res.RetryIn != 2*time.Hour {
		t.Fatalf("second try: %+v", res)
	}
	clock = clock.Add(3 * time.Hour)
	if res, _ := r.w.Consumer.Process(ctx, ref); res.Outcome != events.Done {
		t.Fatalf("third try: %+v", res)
	}
	if at, p, f, _ := r.row(t, ref.UUID); at != 3 || !p || f {
		t.Fatalf("attempts=%d processed=%v failed=%v", at, p, f)
	}
}

func TestHandlerFailureGivesUpMarksFailedAndAlerts(t *testing.T) {
	r := newRig(t)
	log, buf, mu := captureLog()
	r.w.Consumer.Log = log
	var hooks atomic.Int32
	var runs atomic.Int32
	r.w.Consumer.Handle("test.broken", events.Handler{
		Run:    func(context.Context, events.Event) error { runs.Add(1); return errors.New("always broken") },
		Failed: func(context.Context, events.Event, error) error { hooks.Add(1); return nil },
	})
	ref := r.save(t, r.a, "test.broken", map[string]any{}, true)
	r.w.Settle(t) // consumer has MaxAttempts 3
	if runs.Load() != 3 || hooks.Load() != 1 {
		t.Fatalf("runs=%d hooks=%d", runs.Load(), hooks.Load())
	}
	if at, p, f, le := r.row(t, ref.UUID); at != 3 || p || !f || !strings.Contains(le, "always broken") {
		t.Fatalf("attempts=%d processed=%v failed=%v last_error=%q", at, p, f, le)
	}
	mu.Lock()
	out := buf.String()
	mu.Unlock()
	if !strings.Contains(out, "ALERT event failed permanently") || !strings.Contains(out, ref.UUID) || !strings.Contains(out, "level=ERROR") {
		t.Fatalf("failure was not logged loudly:\n%s", out)
	}
	// A failed event is final: neither the queue nor the recovery job touch it again.
	r.w.Bus.Publish(context.Background(), ref)
	if n, _ := r.w.Consumer.Recover(context.Background()); n != 0 {
		t.Fatalf("recovery requeued a failed event")
	}
	if _, err := r.w.Consumer.Drain(context.Background()); err != nil || runs.Load() != 3 {
		t.Fatalf("a failed event ran again: runs=%d %v", runs.Load(), err)
	}
}

func TestPermanentErrorFailsAtOnceAndPanicIsAFailure(t *testing.T) {
	r := newRig(t)
	var runs atomic.Int32
	r.w.Consumer.Handle("test.permanent", events.Handler{Run: func(context.Context, events.Event) error {
		runs.Add(1)
		return events.Permanent(errors.New("bad payload"))
	}})
	r.w.Consumer.Handle("test.panic", events.Handler{Run: func(context.Context, events.Event) error { panic("boom") }})
	p := r.save(t, r.a, "test.permanent", map[string]any{}, true)
	k := r.save(t, r.a, "test.panic", map[string]any{}, true)
	ctx := context.Background()
	if res, _ := r.w.Consumer.Process(ctx, p); res.Outcome != events.Failed || runs.Load() != 1 {
		t.Fatalf("permanent: %+v runs=%d", res, runs.Load())
	}
	res, err := r.w.Consumer.Process(ctx, k)
	if err != nil || res.Outcome != events.Retry {
		t.Fatalf("panic: %+v %v", res, err)
	}
	if _, _, _, le := r.row(t, k.UUID); !strings.Contains(le, "boom") {
		t.Fatalf("panic not recorded: %q", le)
	}
}

func TestUnknownEventTypeIsRetriedThenFailed(t *testing.T) {
	r := newRig(t)
	ref := r.save(t, r.a, "test.nobody_handles_this", map[string]any{}, true)
	r.w.Settle(t)
	if _, _, f, le := r.row(t, ref.UUID); !f || !strings.Contains(le, "no handler") {
		t.Fatalf("failed=%v last_error=%q", f, le)
	}
}

// ---------------------------------------------------------------- redis

func TestRedisDownThenRecovery(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "Shop A", "a.test", "active")
	url, _ := eventstest.RedisURL(t)
	addr := strings.TrimPrefix(strings.SplitN(url, "/0", 2)[0], "redis://")
	proxy := eventstest.NewProxy(t, addr)
	w := eventstest.NewOn(t, "redis://"+proxy.Addr+"/0", d.App, d.Admin, &notify.Recorder{})
	h := newCounter()
	w.Consumer.Handle("test.count", events.Handler{Run: h.run})
	w.Consumer.RecoverEvery = 50 * time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = w.Consumer.Run(ctx) }()
	defer func() { cancel(); <-done }()

	// Redis goes away. A request commits its change and event, and publishing fails.
	proxy.Down()
	var ref events.Ref
	err := d.App.WithTenantTx(db.WithTenantID(ctx, tn.ID), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		ref, err = events.Save(ctx, tx, tn.ID, "test.count", map[string]any{})
		return err
	})
	if err != nil {
		t.Fatalf("the request itself must not need Redis: %v", err)
	}
	if err := w.Bus.Publish(ctx, ref); err == nil {
		t.Fatal("publish to a dead Redis reported success")
	}
	time.Sleep(300 * time.Millisecond) // the consumer keeps trying and nothing is lost meanwhile
	if h.total() != 0 {
		t.Fatal("handled an event that never reached the queue")
	}
	// Redis comes back: the running consumer reconnects and the recovery job republishes the event.
	proxy.Up()
	deadline := time.Now().Add(15 * time.Second)
	for h.times(ref.UUID) == 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if h.times(ref.UUID) != 1 {
		t.Fatalf("handler ran %d times after Redis recovered", h.times(ref.UUID))
	}
	// The handler runs before the consumer records the outcome, so wait for the row instead of reading it once.
	rg := &rig{d: d}
	var processed bool
	for !processed && time.Now().Before(deadline) {
		if _, processed, _, _ = rg.row(t, ref.UUID); !processed {
			time.Sleep(20 * time.Millisecond)
		}
	}
	if !processed {
		t.Fatal("event not processed after recovery")
	}
	if h.times(ref.UUID) != 1 {
		t.Fatalf("handler ran %d times in total", h.times(ref.UUID))
	}
}

func TestRunProcessesPublishedEventsAndStopsOnCancel(t *testing.T) {
	r := newRig(t)
	h := newCounter()
	r.w.Consumer.Handle("test.count", events.Handler{Run: h.run})
	r.w.Consumer.Workers = 4
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = r.w.Consumer.Run(ctx) }()
	var refs []events.Ref
	for i := 0; i < 20; i++ {
		ref := r.save(t, r.a, "test.count", map[string]any{"n": fmt.Sprint(i)}, true)
		refs = append(refs, ref)
		r.w.Bus.Publish(ctx, ref)
	}
	deadline := time.Now().Add(15 * time.Second)
	for h.total() < len(refs) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop after cancel")
	}
	for _, ref := range refs {
		if h.times(ref.UUID) != 1 {
			t.Fatalf("event %s handled %d times", ref.UUID, h.times(ref.UUID))
		}
	}
}

func TestRefRoundTrip(t *testing.T) {
	in := events.Ref{TenantID: 42, UUID: "0f8fad5b-d9cb-469f-a165-70867728950e"}
	out, err := events.ParseRef(in.String())
	if err != nil || out != in {
		t.Fatalf("%+v %v", out, err)
	}
	for _, bad := range []string{"", "x", "1:", ":u", "0:u", "a:b"} {
		if _, err := events.ParseRef(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

func TestRunRetriesAFailedEventAfterTheBackoffWithoutRecovery(t *testing.T) {
	r := newRig(t)
	r.w.Consumer.Backoff = func(int) time.Duration { return 30 * time.Millisecond }
	r.w.Consumer.RecoverEvery = time.Hour // only the consumer's own retry timer can save this
	r.w.Consumer.MaxAttempts = 4
	var calls atomic.Int32
	r.w.Consumer.Handle("test.flaky", events.Handler{Run: func(context.Context, events.Event) error {
		if calls.Add(1) < 3 {
			return errors.New("provider down")
		}
		return nil
	}})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = r.w.Consumer.Run(ctx) }()
	defer func() { cancel(); <-done }()
	ref := r.save(t, r.a, "test.flaky", map[string]any{}, true)
	r.w.Bus.Publish(ctx, ref)
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if _, p, _, _ := r.row(t, ref.UUID); p {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if at, p, f, _ := r.row(t, ref.UUID); !p || f || at != 3 || calls.Load() != 3 {
		t.Fatalf("attempts=%d processed=%v failed=%v calls=%d", at, p, f, calls.Load())
	}
}

// The version is part of the envelope: it is stored, handed to the handler, and cannot be below 1.
func TestEventVersionTravelsInTheEnvelope(t *testing.T) {
	r := newRig(t)
	var mu sync.Mutex
	got := map[string]int{}
	r.w.Consumer.Handle("test.versioned", events.Handler{Run: func(_ context.Context, ev events.Event) error {
		var p struct{ K string }
		if err := json.Unmarshal(ev.Payload, &p); err != nil {
			return err
		}
		mu.Lock()
		got[p.K] = ev.Version
		mu.Unlock()
		return nil
	}})
	save := func(k string, version int) error {
		return r.d.App.WithTenantTx(r.ctx(r.a), func(ctx context.Context, tx pgx.Tx) error {
			var err error
			if version == 0 {
				_, err = events.Save(ctx, tx, r.a.ID, "test.versioned", map[string]string{"K": k})
			} else {
				_, err = events.SaveV(ctx, tx, r.a.ID, "test.versioned", version, map[string]string{"K": k})
			}
			return err
		})
	}
	if err := save("default", 0); err != nil {
		t.Fatal(err)
	}
	if err := save("three", 3); err != nil {
		t.Fatal(err)
	}
	if err := save("zero", -1); err == nil {
		t.Fatal("version below 1 accepted")
	}
	r.w.Settle(t)
	if got["default"] != 1 || got["three"] != 3 {
		t.Fatalf("versions %v", got)
	}
}
