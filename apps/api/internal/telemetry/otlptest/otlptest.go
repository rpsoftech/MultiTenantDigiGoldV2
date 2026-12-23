// Package otlptest is a collector for tests: it keeps what the exporters send over OTLP/HTTP.
package otlptest

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/telemetry"
	colmetric "go.opentelemetry.io/proto/otlp/collector/metrics/v1"
	coltrace "go.opentelemetry.io/proto/otlp/collector/trace/v1"
	metricpb "go.opentelemetry.io/proto/otlp/metrics/v1"
	tracepb "go.opentelemetry.io/proto/otlp/trace/v1"
	"google.golang.org/protobuf/proto"
)

// Collector receives traces and metrics. Call Telemetry.Shutdown before reading it: that sends everything.
type Collector struct {
	Telemetry *telemetry.Telemetry
	URL       string

	mu      sync.Mutex
	raw     strings.Builder
	spans   []*tracepb.Span
	metrics map[string]*metricpb.Metric // the latest report of each
}

// Start runs a collector and turns telemetry on against it until the test ends. Tests that use it change process
// wide state and must not run in parallel.
func Start(t *testing.T) *Collector {
	t.Helper()
	c := &Collector{metrics: map[string]*metricpb.Metric{}}
	srv := httptest.NewServer(c)
	t.Cleanup(srv.Close)
	c.URL = srv.URL
	t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", srv.URL)
	tel, err := telemetry.Setup(context.Background(), telemetry.Options{Endpoint: srv.URL, Service: "test", Env: "test"},
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil || tel == nil {
		t.Fatalf("telemetry setup: %v", err)
	}
	c.Telemetry = tel
	t.Cleanup(tel.Shutdown)
	return c
}

// ServeHTTP implements the two OTLP/HTTP paths.
func (c *Collector) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.raw.Write(body)
	switch r.URL.Path {
	case "/v1/traces":
		var req coltrace.ExportTraceServiceRequest
		if err := proto.Unmarshal(body, &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for _, rs := range req.ResourceSpans {
			for _, ss := range rs.ScopeSpans {
				c.spans = append(c.spans, ss.Spans...)
			}
		}
	case "/v1/metrics":
		var req colmetric.ExportMetricsServiceRequest
		if err := proto.Unmarshal(body, &req); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		for _, rm := range req.ResourceMetrics {
			for _, sm := range rm.ScopeMetrics {
				for _, m := range sm.Metrics {
					c.metrics[m.Name] = m
				}
			}
		}
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// Raw is every byte received, to search for values that must never be sent.
func (c *Collector) Raw() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.raw.String()
}

// Spans are the spans received.
func (c *Collector) Spans() []*tracepb.Span {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]*tracepb.Span(nil), c.spans...)
}

// Value is the last reported value of a counter or gauge, for the point that has the attribute key=value (or the
// point without attributes when key is empty). ok is false when there is no such point.
func (c *Collector) Value(name, key, value string) (float64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.metrics[name]
	if m == nil {
		return 0, false
	}
	points := m.GetSum().GetDataPoints()
	if g := m.GetGauge(); g != nil {
		points = g.GetDataPoints()
	}
	for _, p := range points {
		match := key == "" && len(p.Attributes) == 0
		for _, a := range p.Attributes {
			match = match || (a.Key == key && a.Value.GetStringValue() == value)
		}
		if match {
			if v, ok := p.Value.(*metricpb.NumberDataPoint_AsDouble); ok {
				return v.AsDouble, true
			}
			return float64(p.GetAsInt()), true
		}
	}
	return 0, false
}
