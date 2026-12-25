package wiring_test

import (
	"context"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/telemetry"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/telemetry/otlptest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/wiring"
)

func TestNoTelemetryWithoutAnEndpoint(t *testing.T) {
	c := newEnv(t).open(t)
	deps, err := c.APIDeps()
	if err != nil {
		t.Fatal(err)
	}
	if c.Telemetry != nil || deps.Tracer != nil || c.Log != quiet {
		t.Fatal("telemetry must be off: nothing wrapped, nothing installed")
	}
}

func TestProcessesExportRequestDatabaseRedisAndOutboxTelemetry(t *testing.T) {
	col := otlptest.Start(t) // the collector; the core below starts its own telemetry against it
	e := newEnv(t)
	e.cfg.OTLPEndpoint = col.URL
	tenant := e.db.SeedTenant(t, "Shop A", "a.test", "active")
	if _, err := e.db.Admin.Exec(context.Background(),
		`INSERT INTO events (tenant_id, event_type, next_attempt_at) VALUES ($1, 'test.waiting', now() - interval '1 hour')`, tenant.ID); err != nil {
		t.Fatal(err)
	}
	c, err := wiring.Open(context.Background(), e.cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), "digigold-test")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Redis.FlushDB(context.Background()).Err(); err != nil {
		t.Fatal(err)
	}
	deps, err := c.APIDeps()
	if err != nil {
		t.Fatal(err)
	}
	app, err := server.New(deps)
	if err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest("GET", "/v1/tenant", nil)
	req.Host = "a.test"
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("request: %v %v", resp, err)
	}
	_ = resp.Body.Close()
	if _, err := c.NewWorker(); err != nil {
		t.Fatal(err)
	}
	c.Log.Error("ALERT from the core")
	c.Close() // the last export must still be able to read the outbox

	var trace []byte
	for _, s := range col.Spans() {
		if s.Name == "GET /v1/tenant" {
			trace = s.TraceId
		}
	}
	if trace == nil {
		t.Fatal("no request span")
	}
	var dbSpans, redisSpans int
	for _, s := range col.Spans() {
		if string(s.TraceId) != string(trace) {
			continue
		}
		if strings.HasPrefix(s.Name, "db ") {
			dbSpans++
		}
		if strings.HasPrefix(s.Name, "redis ") {
			redisSpans++
		}
	}
	if dbSpans == 0 || redisSpans == 0 {
		t.Fatalf("the request's trace has %d database and %d redis spans", dbSpans, redisSpans)
	}
	if n, ok := col.Value(telemetry.MetricOutboxBacklog, "", ""); !ok || n != 1 {
		t.Errorf("outbox backlog %v %v, want 1", n, ok)
	}
	if age, ok := col.Value(telemetry.MetricOutboxOldestAge, "", ""); !ok || age < 3500 {
		t.Errorf("oldest event age %v %v", age, ok)
	}
	if n, ok := col.Value(telemetry.MetricCriticalErrors, "", ""); !ok || n != 1 {
		t.Errorf("critical errors %v %v, want 1", n, ok)
	}
	if !strings.Contains(col.Raw(), "digigold-test") {
		t.Error("the service name was not sent")
	}
}
