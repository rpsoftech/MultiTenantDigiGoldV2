package telemetry_test

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/telemetry"
)

type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// A collector address can carry a credential in its user part or its path, and the collector's answer can repeat it.
func TestExportFailuresDoNotLogTheCollectorAddressOrItsAnswer(t *testing.T) {
	refusing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, "bad token body-secret")
	}))
	t.Cleanup(refusing.Close)
	gone := httptest.NewServer(http.NotFoundHandler())
	gone.Close()

	for name, c := range map[string]struct{ url, cause string }{
		"refused":     {refusing.URL, "collector answered 403"},
		"unreachable": {gone.URL, "network: dial tcp"},
	} {
		t.Run(name, func(t *testing.T) {
			endpoint := strings.Replace(c.url, "://", "://user-secret:password-secret@", 1) + "/path-secret"
			t.Setenv("OTEL_EXPORTER_OTLP_ENDPOINT", endpoint)
			t.Setenv("OTEL_BSP_SCHEDULE_DELAY", "10")
			t.Setenv("OTEL_BSP_EXPORT_TIMEOUT", "500")
			out := &lockedBuffer{}
			tel, err := telemetry.Setup(context.Background(), telemetry.Options{Endpoint: endpoint, Service: "test"},
				slog.New(slog.NewTextHandler(out, nil)))
			if err != nil {
				t.Fatal(err)
			}
			_, span := tel.Tracer().Start(context.Background(), "work")
			span.End()
			for end := time.Now().Add(30 * time.Second); !strings.Contains(out.String(), "telemetry export failed"); {
				if time.Now().After(end) {
					t.Fatalf("no export failure was logged: %s", out)
				}
				time.Sleep(10 * time.Millisecond)
			}
			tel.Shutdown()

			logged := out.String()
			if strings.Contains(logged, "secret") {
				t.Errorf("the log holds a secret: %s", logged)
			}
			if !strings.Contains(logged, c.cause) {
				t.Errorf("want the cause %q, got: %s", c.cause, logged)
			}
		})
	}
}
