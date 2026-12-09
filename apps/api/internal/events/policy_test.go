package events_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/eventstest"
)

var errBoom = errors.New("boom for Asha Rao, PAN ABCDE1234F")

func (r *rig) consumer() *events.Consumer {
	return &events.Consumer{DB: r.d.App, Queue: r.w.Queue, Log: eventstest.Quiet,
		MaxAttempts: 3, Backoff: func(int) time.Duration { return time.Millisecond }, RecoverAfter: time.Nanosecond}
}

// settleAll runs the consumers side by side, each recovering and draining, until nothing is open.
func (r *rig) settleAll(t *testing.T, cs ...*events.Consumer) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for r.w.Open(t) > 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%d events still open", r.w.Open(t))
		}
		var wg sync.WaitGroup
		for _, c := range cs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				_, _ = c.Recover(context.Background())
				_, _ = c.Drain(context.Background())
			}()
		}
		wg.Wait()
		time.Sleep(3 * time.Millisecond)
	}
}

func (r *rig) failedNotices(t *testing.T) []events.FailedPayload {
	t.Helper()
	rows, err := r.d.Admin.Query(context.Background(), `SELECT payload FROM events WHERE event_type = 'event.failed' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []events.FailedPayload
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var p events.FailedPayload
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func always(err error) events.Handler {
	return events.Handler{Run: func(context.Context, events.Event) error { return err }}
}

// Every type is retried by its own policy; a type without one uses the consumer default. The attempts column counts.
func TestAttemptsAreCountedPerEventType(t *testing.T) {
	r := newRig(t)
	c := r.w.Consumer
	c.Handle("test.few", events.Handler{Run: always(errBoom).Run, Policy: events.Policy{MaxAttempts: 2}})
	c.Handle("test.many", events.Handler{Run: always(errBoom).Run, Policy: events.Policy{MaxAttempts: 5}})
	c.Handle("test.default", always(errBoom))
	refs := map[string]events.Ref{}
	for _, typ := range []string{"test.few", "test.many", "test.default"} {
		refs[typ] = r.save(t, r.a, typ, map[string]any{}, true)
		r.w.Settle(t)
	}
	for typ, want := range map[string]int{"test.few": 2, "test.many": 5, "test.default": 3} {
		attempts, processed, failed, _ := r.row(t, refs[typ].UUID)
		if attempts != want || processed || !failed {
			t.Errorf("%s: attempts=%d failed=%v, want %d attempts and failed", typ, attempts, failed, want)
		}
	}
}

func TestPolicyBackoffIsUsedUnlessTheConsumerOverridesIt(t *testing.T) {
	r := newRig(t)
	c := &events.Consumer{DB: r.d.App, Queue: r.w.Queue, Log: eventstest.Quiet} // no Backoff of its own
	c.Handle("test.slow", events.Handler{Run: always(errBoom).Run,
		Policy: events.Policy{MaxAttempts: 3, Backoff: events.ExpBackoff(time.Hour, 4*time.Hour)}})
	ref := r.save(t, r.a, "test.slow", map[string]any{}, true)
	res, err := c.Process(context.Background(), ref)
	if err != nil || res.Outcome != events.Retry || res.RetryIn != time.Hour {
		t.Fatalf("%+v %v", res, err)
	}
	if d := events.PolicyMoney.Backoff(3); d != 40*time.Second || events.PolicyMoney.MaxAttempts != 10 || !events.PolicyMoney.TenantVisible {
		t.Fatalf("money policy: %v", d)
	}
	if events.PolicyShort.MaxAttempts >= events.PolicyMoney.MaxAttempts || events.PolicyShort.Backoff(1) >= events.PolicyMoney.Backoff(1) {
		t.Fatal("short policy must try less and wait less than the money policy")
	}
}

// A locked event is failed with a reason, and neither recovery nor a stray queue message touches it again.
func TestLockedEventStaysLocked(t *testing.T) {
	r := newRig(t)
	calls := atomic.Int32{}
	r.w.Consumer.Handle("test.lock", events.Handler{Run: func(context.Context, events.Event) error {
		calls.Add(1)
		return errBoom
	}})
	r.w.Consumer.Handle("test.perm", events.Handler{Run: func(context.Context, events.Event) error {
		return events.Permanent(errors.New("bad config"))
	}})
	ref := r.save(t, r.a, "test.lock", map[string]any{}, true)
	perm := r.save(t, r.a, "test.perm", map[string]any{}, true)
	r.w.Settle(t)
	for uuid, reason := range map[string]string{ref.UUID: events.ReasonRetriesExhausted, perm.UUID: events.ReasonPermanent} {
		var got *string
		var failedAt *time.Time
		if err := r.d.Admin.QueryRow(context.Background(), `SELECT failure_reason, failed_at FROM events WHERE uuid = $1::uuid`, uuid).Scan(&got, &failedAt); err != nil {
			t.Fatal(err)
		}
		if got == nil || *got != reason || failedAt == nil {
			t.Errorf("event %s: reason %v failed_at %v, want %s", uuid, got, failedAt, reason)
		}
	}
	before := calls.Load()
	// Recovery does not republish it and a stray message does not run it.
	if n, err := r.w.Consumer.Recover(context.Background()); err != nil || n != 0 {
		t.Fatalf("recover republished %d locked events (%v)", n, err)
	}
	_ = r.w.Queue.Push(context.Background(), ref)
	if _, err := r.w.Consumer.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if calls.Load() != before {
		t.Fatal("a locked event ran again")
	}
}

// One event.failed per locked event, even with several workers failing the same event at once and duplicate queue
// messages.
func TestEventFailedIsEmittedExactlyOnceUnderConcurrentWorkers(t *testing.T) {
	r := newRig(t)
	const n = 6
	cs := make([]*events.Consumer, 4)
	for i := range cs {
		cs[i] = r.consumer()
		cs[i].Handle("test.race", always(errBoom))
	}
	want := map[string]bool{}
	for i := 0; i < n; i++ {
		ref := r.save(t, r.a, "test.race", map[string]any{"n": i}, true)
		want[ref.UUID] = true
		for j := 0; j < 3; j++ { // duplicate messages
			if err := r.w.Queue.Push(context.Background(), ref); err != nil {
				t.Fatal(err)
			}
		}
	}
	r.settleAll(t, cs...)
	got := map[string]int{}
	for _, p := range r.failedNotices(t) {
		got[p.EventID]++
	}
	if len(got) != n {
		t.Fatalf("%d events have a notice, want %d: %v", len(got), n, got)
	}
	for id, k := range got {
		if k != 1 || !want[id] {
			t.Errorf("event %s has %d notices", id, k)
		}
	}
}

// The notice carries only safe fields, never the payload or the error text, and it never recurses.
func TestEventFailedHoldsOnlySafeFieldsAndNeverRecurses(t *testing.T) {
	r := newRig(t)
	r.w.Consumer.Handle("test.pii", events.Handler{Run: always(errBoom).Run, Policy: events.Policy{TenantVisible: true}})
	ref := r.save(t, r.a, "test.pii", map[string]any{"customer_name": "Asha Rao", "city": "Surat"}, true)
	r.w.Settle(t)

	var raw string
	if err := r.d.Admin.QueryRow(context.Background(), `SELECT payload::text FROM events WHERE event_type = 'event.failed'`).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	_ = json.Unmarshal([]byte(raw), &fields)
	keys := make([]string, 0, len(fields))
	for k := range fields {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if got := strings.Join(keys, ","); got != "attempts,event_id,event_type,failed_at,first_failed_at,reason,tenant_id,tenant_visible" {
		t.Fatalf("fields %s", got)
	}
	for _, leak := range []string{"Asha", "Surat", "ABCDE1234F", "boom", "customer_name"} {
		if strings.Contains(raw, leak) {
			t.Errorf("notice leaks %q: %s", leak, raw)
		}
	}
	if l := eventstest.Leaks(raw); len(l) > 0 {
		t.Errorf("secret scan: %v", l)
	}
	p := r.failedNotices(t)[0]
	var tenantUUID string
	_ = r.d.Admin.QueryRow(context.Background(), `SELECT uuid::text FROM tenants WHERE id = $1`, r.a.ID).Scan(&tenantUUID)
	if p.EventID != ref.UUID || p.EventType != "test.pii" || p.TenantID != tenantUUID || p.Reason != events.ReasonRetriesExhausted ||
		p.Attempts != 3 || !p.TenantVisible || p.FirstFailedAt == "" || p.FailedAt == "" {
		t.Fatalf("notice %+v", p)
	}
	if strings.Contains(raw, fmt.Sprint(r.a.ID)+",") || fields["tenant_id"] == float64(r.a.ID) {
		t.Fatal("internal tenant id in the notice")
	}

	// event.failed with a handler that always fails: own retries, then the plain failed state, no second notice.
	var tries atomic.Int32
	r.w.Consumer.Handle(events.FailedEventType, events.Handler{Run: func(context.Context, events.Event) error {
		tries.Add(1)
		return errBoom
	}})
	// The notice was already processed by the built in logger above, so make a new locked event to get a new notice.
	r.w.Consumer.Handle("test.again", always(errBoom))
	r.save(t, r.a, "test.again", map[string]any{}, true)
	r.w.Settle(t)
	if got := len(r.failedNotices(t)); got != 2 {
		t.Fatalf("%d notices, want 2 (one per locked business event, none for the failing notice)", got)
	}
	if tries.Load() != 3 {
		t.Fatalf("event.failed handler ran %d times, want its own limit of 3", tries.Load())
	}
	var failed int
	_ = r.d.Admin.QueryRow(context.Background(), `SELECT count(*) FROM events WHERE event_type = 'event.failed' AND failed_at IS NOT NULL AND failure_reason = 'retries_exhausted'`).Scan(&failed)
	if failed != 1 {
		t.Fatalf("%d locked event.failed rows, want 1", failed)
	}
}

// The payload shape is an external contract, version 1.
func TestFailedPayloadShapeIsVersion1(t *testing.T) {
	b, err := json.Marshal(events.FailedPayload{EventID: "e", EventType: "t", TenantID: "u", Reason: "permanent", Attempts: 1,
		FirstFailedAt: "a", FailedAt: "b", TenantVisible: true})
	want := `{"event_id":"e","event_type":"t","tenant_id":"u","reason":"permanent","attempts":1,"first_failed_at":"a","failed_at":"b","tenant_visible":true}`
	if err != nil || string(b) != want {
		t.Fatalf("%s %v", b, err)
	}
}

// Operators can list locked events and put one back to work.
func TestListFailedAndRequeue(t *testing.T) {
	r := newRig(t)
	var fixed atomic.Bool
	r.w.Consumer.Handle("test.fixable", events.Handler{Run: func(context.Context, events.Event) error {
		if fixed.Load() {
			return nil
		}
		return errBoom
	}})
	a := r.save(t, r.a, "test.fixable", map[string]any{}, true)
	b := r.save(t, r.b, "test.fixable", map[string]any{}, true)
	r.w.Settle(t)

	all, err := r.w.Consumer.ListFailed(context.Background(), 0, "test.fixable", 0)
	if err != nil || len(all) != 2 {
		t.Fatalf("%v %v", all, err)
	}
	onlyA, _ := r.w.Consumer.ListFailed(context.Background(), r.a.ID, "", 10)
	var biz []events.FailedEvent
	for _, f := range onlyA {
		if f.Type == "test.fixable" {
			biz = append(biz, f)
		}
	}
	if len(biz) != 1 || biz[0].UUID != a.UUID || biz[0].Reason != events.ReasonRetriesExhausted || biz[0].Attempts != 3 || biz[0].FailedAt.IsZero() {
		t.Fatalf("tenant filter: %+v", biz)
	}

	// Another tenant's id cannot requeue it; an event that is not failed cannot be requeued.
	if err := r.w.Consumer.Requeue(context.Background(), r.b.ID, a.UUID); !errors.Is(err, events.ErrNotFailed) {
		t.Fatalf("cross tenant requeue: %v", err)
	}
	ok := r.save(t, r.a, "test.fixable", map[string]any{}, true)
	_ = ok

	fixed.Store(true)
	if err := r.w.Consumer.Requeue(context.Background(), r.a.ID, a.UUID); err != nil {
		t.Fatal(err)
	}
	r.w.Settle(t)
	if _, processed, failed, _ := r.row(t, a.UUID); !processed || failed {
		t.Fatalf("requeued event: processed=%v failed=%v", processed, failed)
	}
	if _, _, failed, _ := r.row(t, b.UUID); !failed {
		t.Fatal("the other tenant's event changed")
	}
	if err := r.w.Consumer.Requeue(context.Background(), r.a.ID, a.UUID); !errors.Is(err, events.ErrNotFailed) {
		t.Fatalf("requeue of a processed event: %v", err)
	}
	var requeued, attempts int
	_ = r.d.Admin.QueryRow(context.Background(), `SELECT requeued_count, attempts FROM events WHERE uuid = $1::uuid`, a.UUID).Scan(&requeued, &attempts)
	if requeued != 1 || attempts != 1 {
		t.Fatalf("requeued_count=%d attempts=%d", requeued, attempts)
	}
}

// A panic in the consumer is logged and survived; the consumer stops cleanly when asked.
func TestConsumerSurvivesAPanic(t *testing.T) {
	var buf bytes.Buffer
	var mu sync.Mutex
	log := slog.New(slog.NewTextHandler(guardedWriter{&mu, &buf}, nil))
	c := &events.Consumer{Log: log, Workers: 1, RecoverEvery: time.Hour} // no Queue: the worker panics on its first Pop
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { _ = c.Run(ctx); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for {
		mu.Lock()
		s := buf.String()
		mu.Unlock()
		if strings.Contains(s, "ALERT event worker panicked") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no alert in the log: %s", s)
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not stop")
	}
}

type guardedWriter struct {
	mu *sync.Mutex
	b  *bytes.Buffer
}

func (w guardedWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.b.Write(p)
}

// The hard case: two workers hold the same event because the first one's lease ran out while its handler was still
// busy. Both fail it. Only the one whose update locks the row saves the notice.
func TestEventFailedIsEmittedOnceWhenTwoWorkersFailTheSameEvent(t *testing.T) {
	r := newRig(t)
	mk := func() *events.Consumer {
		c := r.consumer()
		c.MaxAttempts = 1
		c.Lease = 30 * time.Millisecond
		c.Handle("test.slowfail", events.Handler{Run: func(context.Context, events.Event) error {
			time.Sleep(150 * time.Millisecond)
			return errBoom
		}})
		return c
	}
	c1, c2 := mk(), mk()
	ref := r.save(t, r.a, "test.slowfail", map[string]any{}, true)
	var wg sync.WaitGroup
	wg.Add(2)
	go func() { defer wg.Done(); _, _ = c1.Process(context.Background(), ref) }()
	go func() {
		defer wg.Done()
		time.Sleep(60 * time.Millisecond) // the first lease is over, the first handler is still running
		_, _ = c2.Process(context.Background(), ref)
	}()
	wg.Wait()
	if n := len(r.failedNotices(t)); n != 1 {
		t.Fatalf("%d notices for one locked event, want 1", n)
	}
}
