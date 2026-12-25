package wiring

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestHeartbeatOffWhenEmpty(t *testing.T) {
	if newHeartbeat("", "worker", slog.Default()) != nil {
		t.Fatal("an empty address must turn the heartbeat off")
	}
}

func TestHeartbeatCallsTheAddressAndOnlyLogsFailures(t *testing.T) {
	var calls, status atomic.Int32
	status.Store(http.StatusOK)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/push/SECRET-TOKEN" {
			calls.Add(1)
		}
		w.WriteHeader(int(status.Load()))
	}))
	defer srv.Close()
	var logs bytes.Buffer
	beat := newHeartbeat(srv.URL+"/push/SECRET-TOKEN", "backup.run", slog.New(slog.NewTextHandler(&logs, nil)))

	beat(context.Background())
	if calls.Load() != 1 || logs.Len() != 0 {
		t.Fatalf("calls %d, logs %q", calls.Load(), logs.String())
	}

	status.Store(http.StatusInternalServerError)
	beat(context.Background())
	if !strings.Contains(logs.String(), "heartbeat not sent") || !strings.Contains(logs.String(), "status 500") {
		t.Fatalf("a refused call is not logged: %q", logs.String())
	}

	logs.Reset()
	srv.Close()
	beat(context.Background())
	if !strings.Contains(logs.String(), "heartbeat not sent") {
		t.Fatalf("an unreachable address is not logged: %q", logs.String())
	}
	if strings.Contains(logs.String(), "SECRET-TOKEN") {
		t.Fatalf("address logged: %s", logs.String())
	}
}

func TestBeatWhileIsSilentWhenNotHealthy(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var checks, beats atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Healthy for the first two passes only.
		beatWhile(ctx, time.Millisecond, func(context.Context) bool { return checks.Add(1) <= 2 },
			func(context.Context) { beats.Add(1) })
	}()
	deadline := time.Now().Add(5 * time.Second)
	for checks.Load() < 6 {
		if time.Now().After(deadline) {
			t.Fatal("the loop stopped checking")
		}
		time.Sleep(time.Millisecond)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the loop did not stop")
	}
	if beats.Load() != 2 {
		t.Fatalf("beats %d, want 2", beats.Load())
	}
}
