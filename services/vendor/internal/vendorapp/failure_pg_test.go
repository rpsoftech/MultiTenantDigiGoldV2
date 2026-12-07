package vendorapp

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestDatabaseDownIsAnErrorNotAnAnswer(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	h.rate(Gold, 7_500_000)
	if r := h.call(a, "GET", "/readyz", nil, nil); r.Status != 200 {
		t.Fatalf("ready: %d", r.Status)
	}
	h.app.Close()
	if r := do(t, mustReq("GET", h.api.URL+"/readyz")); r.Status != 503 {
		t.Errorf("readyz with the database down: %d", r.Status)
	}
	for _, c := range []struct{ method, path string }{{"GET", "/v1/orders"}, {"GET", "/v1/settlements"}, {"GET", "/v1/rates/latest?metal=gold"}} {
		if r := h.call(a, c.method, c.path, nil, nil); r.Status != 500 || r.code(t) != "internal" {
			t.Errorf("%s: %d %s", c.path, r.Status, r.Body)
		}
	}
	if r := h.opCall("GET", "/operator/api/tenants", nil, nil); r.Status != 500 {
		t.Errorf("operator: %d", r.Status)
	}
	// The error text never reaches the client.
	if r := h.call(a, "GET", "/v1/orders", nil, nil); len(r.Body) > 80 {
		t.Errorf("long error body: %s", r.Body)
	}
}

func TestCancelledContextStopsWork(t *testing.T) {
	h := newHarness(t)
	h.tenant("A", "active")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.svc.LatestRate(ctx, Gold); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	if _, err := h.svc.Tenants(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	dctx, dcancel := context.WithTimeout(context.Background(), time.Nanosecond)
	defer dcancel()
	time.Sleep(time.Millisecond)
	if _, _, err := h.svc.PublishRate(dctx, "op", Gold, 100, nil); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("%v", err)
	}
	if h.count("vendor_rates", "true") != 0 {
		t.Fatal("a cancelled publish stored a rate")
	}
}

func TestConnectRejectsBadInput(t *testing.T) {
	if _, err := Connect(context.Background(), "://nope", ""); err == nil {
		t.Fatal("bad url accepted")
	}
	if _, err := Connect(context.Background(), "postgres://u:p@127.0.0.1:1/x?connect_timeout=1", ""); err == nil {
		t.Fatal("unreachable database accepted")
	}
}
