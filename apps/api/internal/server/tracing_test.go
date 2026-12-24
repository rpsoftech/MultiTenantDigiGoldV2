package server_test

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/telemetry/otlptest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
)

func attr(s *tracepb.Span, key string) (string, int64, bool) {
	for _, a := range s.Attributes {
		if a.Key == key {
			return a.Value.GetStringValue(), a.Value.GetIntValue(), true
		}
	}
	return "", 0, false
}

func TestRequestSpans(t *testing.T) {
	c := otlptest.Start(t)
	const tenantUUID = "11111111-1111-1111-1111-111111111111"
	app := mustNew(t, server.Deps{Logger: quiet, DB: pinger{}, TLSAskToken: askToken, Tracer: c.Telemetry.Tracer(),
		Resolver: &tenancy.Resolver{Store: memStore{"active.test": {ID: 987654, UUID: tenantUUID, Name: "Shop-Name-Zed", Status: tenancy.StatusActive}}}})
	app.Get("/things/:id", func(ctx fiber.Ctx) error { return ctx.SendStatus(fiber.StatusOK) })
	app.Get("/boom", func(fiber.Ctx) error { panic("panic-detail") })
	app.Get("/fail", func(fiber.Ctx) error { return fiber.NewError(fiber.StatusTeapot, "error-detail") })

	send := func(method, path string) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader("body-secret"))
		req.Host = "active.test"
		req.Header.Set("Authorization", "Bearer header-secret")
		req.Header.Set("Traceparent", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01")
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
	}
	send("GET", "/v1/tenant?token=query-secret")
	send("GET", "/things/path-secret")
	send("GET", "/boom")
	send("GET", "/fail")
	send("GET", "/nowhere/path-secret-2")
	send("GET", "/healthz")
	send("GET", "/readyz")
	c.Telemetry.Shutdown()

	spans := map[string]*tracepb.Span{}
	for _, s := range c.Spans() {
		spans[s.Name] = s
	}
	if len(c.Spans()) != 5 {
		t.Fatalf("want 5 spans (health probes are not traced), got %v", spans)
	}
	for name, status := range map[string]int64{"GET /v1/tenant": 200, "GET /things/:id": 200, "GET /boom": 500, "GET /fail": 418, "GET": 404} {
		s := spans[name]
		if s == nil {
			t.Fatalf("no span %q in %v", name, spans)
		}
		if _, got, _ := attr(s, "http.response.status_code"); got != status {
			t.Errorf("%s: status %d, want %d", name, got, status)
		}
		if failed := s.Status.GetCode() == tracepb.Status_STATUS_CODE_ERROR; failed != (status >= 500) {
			t.Errorf("%s: failed=%v", name, failed)
		}
		if len(s.ParentSpanId) != 0 {
			t.Errorf("%s: a caller's trace headers must be ignored", name)
		}
		if rid, _, ok := attr(s, "request.id"); !ok || rid == "" {
			t.Errorf("%s: no request id", name)
		}
	}
	if id, _, _ := attr(spans["GET /v1/tenant"], "tenant.id"); id != tenantUUID {
		t.Errorf("tenant.id = %q", id)
	}
	if _, _, ok := attr(spans["GET /things/:id"], "tenant.id"); ok {
		t.Error("a route without a tenant has no tenant.id")
	}
	for _, bad := range []string{"query-secret", "path-secret", "header-secret", "body-secret", "panic-detail",
		"error-detail", "Shop-Name-Zed", "987654", "active.test"} {
		if strings.Contains(c.Raw(), bad) {
			t.Errorf("%q reached the collector", bad)
		}
	}
}
