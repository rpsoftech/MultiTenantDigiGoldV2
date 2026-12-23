package telemetry_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/telemetry"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/telemetry/otlptest"
	"go.opentelemetry.io/otel"
)

func TestOffWithoutAnEndpoint(t *testing.T) {
	before := otel.GetTracerProvider()
	log := slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))
	tel, err := telemetry.Setup(context.Background(), telemetry.Options{Service: "test"}, log)
	if err != nil || tel != nil || tel.Enabled() {
		t.Fatalf("want telemetry off, got %v %v", tel, err)
	}
	if tel.Tracer() != nil || tel.DBTracer() != nil || tel.RedisHook() != nil {
		t.Fatal("an off telemetry must hand out nothing to install")
	}
	if tel.Logger(log) != log {
		t.Fatal("an off telemetry must leave the logger alone")
	}
	if err := tel.ObserveOutbox(func(context.Context) (int64, float64, error) { panic("read while off") }); err != nil {
		t.Fatal(err)
	}
	telemetry.PaymentRefund(context.Background(), telemetry.RefundDone)
	tel.Shutdown()
	if otel.GetTracerProvider() != before {
		t.Fatal("the global tracer provider changed")
	}
}

func TestCountersAndOutboxGaugeReachTheCollector(t *testing.T) {
	c := otlptest.Start(t)
	ctx := context.Background()
	var out bytes.Buffer
	log := c.Telemetry.Logger(slog.New(slog.NewTextHandler(&out, nil))).With("job", "x").WithGroup("g")

	log.Error("ALERT backup failed", "error", errors.New("secret-detail"))
	log.ErrorContext(ctx, "panic", "panic", "boom")
	log.Error("auth failed") // an error, but not one that needs a person
	log.Warn("ALERT only a warning")
	telemetry.PaymentRefund(ctx, telemetry.RefundDone)
	telemetry.PaymentRefund(ctx, telemetry.RefundDone)
	telemetry.PaymentRefund(ctx, telemetry.RefundFailed)
	if err := c.Telemetry.ObserveOutbox(func(context.Context) (int64, float64, error) { return 7, 42, nil }); err != nil {
		t.Fatal(err)
	}
	c.Telemetry.Shutdown()

	for _, w := range []struct {
		name, key, value string
		want             float64
	}{
		{telemetry.MetricCriticalErrors, "", "", 2},
		{telemetry.MetricPaymentRefunds, "outcome", telemetry.RefundDone, 2},
		{telemetry.MetricPaymentRefunds, "outcome", telemetry.RefundFailed, 1},
		{telemetry.MetricOutboxBacklog, "", "", 7},
		{telemetry.MetricOutboxOldestAge, "", "", 42},
	} {
		if got, ok := c.Value(w.name, w.key, w.value); !ok || got != w.want {
			t.Errorf("%s %s=%s: got %v (%v), want %v", w.name, w.key, w.value, got, ok, w.want)
		}
	}
	if !strings.Contains(out.String(), "ALERT backup failed") || !strings.Contains(out.String(), "job=x") {
		t.Errorf("the log line must still be written: %s", out.String())
	}
	if strings.Contains(c.Raw(), "secret-detail") || strings.Contains(c.Raw(), "backup failed") {
		t.Error("log text reached the collector")
	}
}

func TestCountersStartAtZero(t *testing.T) {
	c := otlptest.Start(t)
	c.Telemetry.Shutdown()
	for _, w := range [][3]string{
		{telemetry.MetricCriticalErrors, "", ""},
		{telemetry.MetricPaymentRefunds, "outcome", telemetry.RefundDone},
		{telemetry.MetricPaymentRefunds, "outcome", telemetry.RefundFailed},
	} {
		if got, ok := c.Value(w[0], w[1], w[2]); !ok || got != 0 {
			t.Errorf("%v: got %v (%v), want a zero point", w, got, ok)
		}
	}
}

func TestRedisSpansHoldNoKeysOrValuesAndNeedAParent(t *testing.T) {
	c := otlptest.Start(t)
	rc := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	defer rc.Close()
	rc.AddHook(c.Telemetry.RedisHook())

	ctx := context.Background()
	if err := rc.Set(ctx, "polled-key", "v", 0).Err(); err != nil { // no parent: no span
		t.Fatal(err)
	}
	pctx, parent := c.Telemetry.Tracer().Start(ctx, "parent")
	if err := rc.Set(pctx, "otp:+919876543210", "123456", 0).Err(); err != nil {
		t.Fatal(err)
	}
	if err := rc.Get(pctx, "missing-key-9876").Err(); !errors.Is(err, redis.Nil) {
		t.Fatal(err)
	}
	if err := rc.Incr(pctx, "otp:+919876543210").Err(); err != nil {
		t.Fatal(err)
	}
	_ = rc.HGet(pctx, "otp:+919876543210", "f").Err() // wrong type: an error
	pipe := rc.Pipeline()
	pipe.Set(pctx, "pipe-key-5555", "pipe-value", 0)
	if _, err := pipe.Exec(pctx); err != nil {
		t.Fatal(err)
	}
	parent.End()
	c.Telemetry.Shutdown()

	got := map[string]int{}
	failed := map[string]bool{}
	for _, s := range c.Spans() {
		got[s.Name]++
		if s.Status.GetCode() != 0 {
			failed[s.Name] = true
		}
	}
	for name, n := range map[string]int{"parent": 1, "redis set": 1, "redis get": 1, "redis incr": 1, "redis hget": 1} {
		if got[name] != n {
			t.Errorf("spans %q: %d, want %d (all: %v)", name, got[name], n, got)
		}
	}
	if got["redis pipeline"] == 0 {
		t.Errorf("no pipeline span: %v", got)
	}
	if failed["redis get"] || !failed["redis hget"] {
		t.Errorf("a missing key is not a failure, a wrong type is: %v", failed)
	}
	for _, s := range []string{"9876543210", "123456", "missing-key", "pipe-key", "pipe-value", "polled-key", "WRONGTYPE"} {
		if strings.Contains(c.Raw(), s) {
			t.Errorf("%q reached the collector", s)
		}
	}
}

func TestAFailedOutboxReadLeavesTheOtherMetrics(t *testing.T) {
	c := otlptest.Start(t)
	if err := c.Telemetry.ObserveOutbox(func(context.Context) (int64, float64, error) {
		return 0, 0, errors.New("database down")
	}); err != nil {
		t.Fatal(err)
	}
	telemetry.PaymentRefund(context.Background(), telemetry.RefundFailed)
	c.Telemetry.Shutdown()
	if got, ok := c.Value(telemetry.MetricPaymentRefunds, "outcome", telemetry.RefundFailed); !ok || got != 1 {
		t.Errorf("refunds %v %v, want 1", got, ok)
	}
	if _, ok := c.Value(telemetry.MetricOutboxBacklog, "", ""); ok {
		t.Error("a backlog that could not be read must not be reported")
	}
}

func TestZerosAreSentAtStart(t *testing.T) {
	c := otlptest.Start(t)
	for end := time.Now().Add(10 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		if _, ok := c.Value(telemetry.MetricCriticalErrors, "", ""); ok {
			return
		}
		if time.Now().After(end) {
			t.Fatal("no metrics before the first interval")
		}
	}
}
