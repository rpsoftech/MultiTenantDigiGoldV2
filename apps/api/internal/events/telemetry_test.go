package events_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/telemetry/otlptest"
)

func TestBacklogCountsOpenEventsOfEveryTenant(t *testing.T) {
	r := newRig(t)
	c := r.w.Consumer
	ctx := context.Background()
	if n, age, err := c.Backlog(ctx); err != nil || n != 0 || age != 0 {
		t.Fatalf("empty outbox: %d %v %v", n, age, err)
	}
	r.save(t, r.a, "test.backlog", map[string]any{}, true)
	old := r.save(t, r.b, "test.backlog", map[string]any{}, true)
	done := r.save(t, r.a, "test.backlog", map[string]any{}, true)
	failed := r.save(t, r.b, "test.backlog", map[string]any{}, true)
	later := r.save(t, r.a, "test.backlog", map[string]any{}, true)
	for sql, id := range map[string]string{
		// An hour old event that waits out a retry delay is not behind.
		`UPDATE events SET created_at = now() - interval '9 hours', next_attempt_at = now() + interval '1 hour' WHERE uuid = $1::uuid`:     later.UUID,
		`UPDATE events SET created_at = now() - interval '2 hours', next_attempt_at = now() - interval '1 hour' WHERE uuid = $1::uuid`:     old.UUID,
		`UPDATE events SET created_at = now() - interval '9 hours', processed_at = now() WHERE uuid = $1::uuid`:                            done.UUID,
		`UPDATE events SET created_at = now() - interval '9 hours', failed_at = now(), failure_reason = 'permanent' WHERE uuid = $1::uuid`: failed.UUID,
	} {
		if _, err := r.d.Admin.Exec(ctx, sql, id); err != nil {
			t.Fatal(err)
		}
	}
	c.Now = func() time.Time { return time.Now() }
	n, age, err := c.Backlog(ctx)
	if err != nil || n != 2 || age < 3590 || age > 3700 {
		t.Fatalf("open %d, oldest %vs, err %v; want 2 and about an hour", n, age, err)
	}
}

func TestEventSpanCarriesTypeAndOutcomeOnly(t *testing.T) {
	r := newRig(t)
	col := otlptest.Start(t)
	c := r.w.Consumer
	c.Handle("test.traced", events.Handler{Run: func(_ context.Context, ev events.Event) error {
		if strings.Contains(string(ev.Payload), "fail") {
			return events.Permanent(errors.New("handler-error-detail"))
		}
		return nil
	}})
	ok := r.save(t, r.a, "test.traced", map[string]any{"note": "payload-detail"}, true)
	bad := r.save(t, r.a, "test.traced", map[string]any{"note": "payload-detail fail"}, true)
	for _, ref := range []events.Ref{ok, bad} {
		if _, err := c.Process(context.Background(), ref); err != nil {
			t.Fatal(err)
		}
	}
	col.Telemetry.Shutdown()

	spans, failed := 0, 0
	for _, s := range col.Spans() {
		if s.Name != "event test.traced" {
			continue
		}
		spans++
		if s.Status.GetCode() != 0 {
			failed++
		}
	}
	if spans != 2 || failed != 1 {
		t.Fatalf("spans %d, failed %d, want 2 and 1", spans, failed)
	}
	for _, bad := range []string{"payload-detail", "handler-error-detail", ok.UUID} {
		if strings.Contains(col.Raw(), bad) {
			t.Errorf("%q reached the collector", bad)
		}
	}
}
