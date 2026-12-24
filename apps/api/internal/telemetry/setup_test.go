package telemetry_test

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/telemetry"
	"go.opentelemetry.io/otel"
)

// A Setup that fails on the resource settings must not leave exporters behind. A shut down exporter cannot be seen
// from outside, so this checks that none was built: each one reports the unreadable timeout as it is built.
func TestNoExporterIsBuiltWhenTheResourceSettingsAreBad(t *testing.T) {
	built := &lockedBuffer{}
	otel.SetLogger(funcr.New(func(prefix, args string) { _, _ = built.Write([]byte(prefix + args + "\n")) }, funcr.Options{}))
	t.Cleanup(func() { otel.SetLogger(logr.Discard()) })
	t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "not-a-number")
	setup := func() (*telemetry.Telemetry, error) {
		return telemetry.Setup(context.Background(), telemetry.Options{Endpoint: "http://127.0.0.1:1", Service: "test"},
			slog.New(slog.DiscardHandler))
	}

	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "no-equals-sign")
	tel, err := setup()
	if tel != nil || err == nil || !strings.Contains(err.Error(), "telemetry: resource") {
		t.Fatalf("want a resource error, got %v %v", tel, err)
	}
	if got := built.String(); got != "" {
		t.Errorf("an exporter was built and left running: %s", got)
	}

	// The same settings do show once exporters are built, so the check above is not empty.
	t.Setenv("OTEL_RESOURCE_ATTRIBUTES", "")
	tel, err = setup()
	if err != nil {
		t.Fatal(err)
	}
	tel.Shutdown()
	if !strings.Contains(built.String(), "TIMEOUT") {
		t.Fatalf("the exporters did not report the bad timeout: %q", built)
	}
}
