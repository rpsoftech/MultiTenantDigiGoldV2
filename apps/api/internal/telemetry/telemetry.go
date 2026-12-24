// Package telemetry sends traces and metrics to an OpenTelemetry collector. It is off unless an endpoint is
// configured: then nothing is installed, no connection is made and every method does nothing.
//
// Spans and metrics never carry personal data or secrets. Span names and attributes are fixed words, route
// templates, query and command names, status codes and the tenant's public uuid. Request paths, query strings,
// headers, bodies, SQL text, query arguments, Redis keys and values and error messages are never recorded.
package telemetry

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/exporters/otlp/otlpmetric/otlpmetrichttp"
	"go.opentelemetry.io/otel/exporters/otlp/otlptrace/otlptracehttp"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/resource"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"
)

// scope names the instrumentation in every span and metric.
const scope = "digigold"

// shutdownTimeout bounds the last flush, so a collector that is down cannot hold up a stop.
const shutdownTimeout = 3 * time.Second

// Options says whether telemetry is on and who is sending.
type Options struct {
	// Endpoint is OTEL_EXPORTER_OTLP_ENDPOINT. Empty turns telemetry off. The exporters read the address and the
	// other OTEL_EXPORTER_OTLP_* settings from the environment themselves.
	Endpoint string
	Service  string // default service.name; OTEL_SERVICE_NAME overrides it
	Version  string
	Env      string
}

// Telemetry is the running exporters. A nil *Telemetry is valid and means telemetry is off.
type Telemetry struct {
	traces  *sdktrace.TracerProvider
	metrics *sdkmetric.MeterProvider
	log     *slog.Logger
}

// Setup starts the exporters and installs them as the process's global providers. It returns nil, nil when
// Options.Endpoint is empty. A collector that cannot be reached is not an error: exports run in the background and a
// failure is only logged.
func Setup(ctx context.Context, o Options, log *slog.Logger) (*Telemetry, error) {
	if o.Endpoint == "" {
		return nil, nil
	}
	attrs := []attribute.KeyValue{attribute.String("service.name", o.Service)}
	if o.Version != "" {
		attrs = append(attrs, attribute.String("service.version", o.Version))
	}
	if o.Env != "" {
		attrs = append(attrs, attribute.String("deployment.environment.name", o.Env))
	}
	// The resource comes first: it can fail on a bad setting, and then there is no exporter to shut down.
	// Later options win, so the OTEL_SERVICE_NAME and OTEL_RESOURCE_ATTRIBUTES settings override the defaults. No
	// host or process detectors: a command line can hold anything.
	res, err := resource.New(ctx, resource.WithAttributes(attrs...), resource.WithFromEnv(), resource.WithTelemetrySDK())
	if err != nil {
		return nil, fmt.Errorf("telemetry: resource: %w", err)
	}
	te, err := otlptracehttp.New(ctx)
	if err != nil {
		return nil, fmt.Errorf("telemetry: trace exporter: %w", err)
	}
	me, err := otlpmetrichttp.New(ctx)
	if err != nil {
		_ = te.Shutdown(ctx)
		return nil, fmt.Errorf("telemetry: metric exporter: %w", err)
	}
	t := &Telemetry{
		traces:  sdktrace.NewTracerProvider(sdktrace.WithBatcher(te), sdktrace.WithResource(res)),
		metrics: sdkmetric.NewMeterProvider(sdkmetric.WithReader(sdkmetric.NewPeriodicReader(me)), sdkmetric.WithResource(res)),
		log:     log,
	}
	otel.SetErrorHandler(otel.ErrorHandlerFunc(func(err error) { log.Warn("telemetry export failed", "cause", cause(err)) }))
	otel.SetTracerProvider(t.traces)
	otel.SetMeterProvider(t.metrics)
	if err := startCounters(ctx, t.metrics.Meter(scope)); err != nil {
		t.Shutdown()
		return nil, fmt.Errorf("telemetry: counters: %w", err)
	}
	// Send the zeros now: a series that first shows up at 1 is not seen as an increase. In the background, so a
	// collector that is down does not delay the start.
	go func() {
		fctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		_ = t.metrics.ForceFlush(fctx)
	}()
	return t, nil
}

// Enabled reports whether telemetry is on.
func (t *Telemetry) Enabled() bool { return t != nil }

// Tracer returns the tracer for request spans, or nil when telemetry is off.
func (t *Telemetry) Tracer() trace.Tracer {
	if t == nil {
		return nil
	}
	return t.traces.Tracer(scope)
}

// Shutdown sends what is still buffered and stops the exporters. A failure is logged, not returned: the process is
// stopping anyway.
func (t *Telemetry) Shutdown() {
	if t == nil {
		return
	}
	counters.Store(nil)
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	// Both at once: a slow flush of the traces must not leave the metrics no time.
	traces := make(chan error, 1)
	go func() { traces <- t.traces.Shutdown(ctx) }()
	metrics := t.metrics.Shutdown(ctx)
	if err := errors.Join(<-traces, metrics); err != nil {
		t.log.Warn("telemetry did not flush", "cause", cause(err))
	}
}
