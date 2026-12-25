package vendorapp

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestPublishRateAndHistory(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a := h.tenant("A", "active")

	t0 := time.Now().Add(-time.Hour)
	for i, p := range []int64{7_400_000, 7_410_000, 7_420_000} {
		at := t0.Add(time.Duration(i) * time.Minute)
		if _, _, err := h.svc.PublishRate(ctx, "op", Gold, p, &at); err != nil {
			t.Fatal(err)
		}
	}
	h.rate(Silver, 90_000)

	latest, err := h.svc.LatestRate(ctx, Gold)
	if err != nil || latest.RatePaiseG != 7_420_000 || latest.PublishedBy != "test" && latest.PublishedBy != "op" {
		t.Fatalf("%+v %v", latest, err)
	}
	hist, err := h.svc.RateHistory(ctx, Gold, time.Unix(0, 0), time.Now().Add(time.Hour), 10)
	if err != nil || len(hist) != 3 || hist[0].RatePaiseG != 7_420_000 || hist[2].RatePaiseG != 7_400_000 {
		t.Fatalf("newest first expected: %+v %v", hist, err)
	}
	// from is inclusive, to exclusive
	hist, _ = h.svc.RateHistory(ctx, Gold, t0.Add(time.Minute), t0.Add(2*time.Minute), 10)
	if len(hist) != 1 || hist[0].RatePaiseG != 7_410_000 {
		t.Fatalf("window: %+v", hist)
	}
	if hist, _ = h.svc.RateHistory(ctx, Gold, time.Unix(0, 0), time.Now().Add(time.Hour), 2); len(hist) != 2 {
		t.Fatalf("limit: %d", len(hist))
	}
	if _, err := h.svc.LatestRate(ctx, "platinum"); !errors.Is(err, ErrBadMetal) {
		t.Fatal(err)
	}

	// Over HTTP, signed, for a tenant.
	var got Rate
	r := h.call(a, "GET", "/v1/rates/latest?metal=silver", nil, nil)
	r.json(t, &got)
	if r.Status != 200 || got.RatePaiseG != 90_000 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	var list struct{ Rates []Rate }
	r = h.call(a, "GET", "/v1/rates/history?metal=gold&limit=2", nil, nil)
	r.json(t, &list)
	if r.Status != 200 || len(list.Rates) != 2 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	for path, want := range map[string]int{
		"/v1/rates/latest?metal=platinum":        400,
		"/v1/rates/history?metal=gold&from=nope": 400,
		"/v1/rates/history?metal=gold&to=nope":   400,
		"/v1/rates/history?metal=x":              400,
	} {
		if r := h.call(a, "GET", path, nil, nil); r.Status != want {
			t.Errorf("%s: %d", path, r.Status)
		}
	}
}

func TestPublishRateRules(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	now := time.Now()
	future := now.Add(time.Hour)
	old := now.Add(-time.Hour)
	if _, _, err := h.svc.PublishRate(ctx, "op", "platinum", 100, nil); !errors.Is(err, ErrBadMetal) {
		t.Errorf("metal: %v", err)
	}
	for _, p := range []int64{0, -5, MaxRatePaiseG + 1} {
		if _, _, err := h.svc.PublishRate(ctx, "op", Gold, p, nil); !errors.Is(err, ErrBadRate) {
			t.Errorf("rate %d: %v", p, err)
		}
	}
	if _, _, err := h.svc.PublishRate(ctx, "op", Gold, 100, &future); !errors.Is(err, ErrBadTime) {
		t.Errorf("future: %v", err)
	}
	h.rate(Gold, 7_000_000)
	if _, _, err := h.svc.PublishRate(ctx, "op", Gold, 7_100_000, &old); !errors.Is(err, ErrOlderRate) {
		t.Errorf("older: %v", err)
	}
	// Another metal has its own history.
	if _, _, err := h.svc.PublishRate(ctx, "op", Silver, 90_000, &old); err != nil {
		t.Errorf("silver independent: %v", err)
	}
	if n := h.count("vendor_rates", "true"); n != 2 {
		t.Errorf("rejected rates were stored: %d rows", n)
	}
}

func TestRatesAreAppendOnly(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.rate(Gold, 7_000_000)
	for _, sql := range []string{
		"UPDATE vendor_rates SET rate_paise_g = 1",
		"DELETE FROM vendor_rates",
		"TRUNCATE vendor_rates",
	} {
		if _, err := h.admin.Exec(ctx, sql); err == nil {
			t.Errorf("owner could run %q", sql)
		}
		if _, err := h.app.Exec(ctx, sql); err == nil {
			t.Errorf("app role could run %q", sql)
		}
	}
	if _, err := h.admin.Exec(ctx, "UPDATE vendor_audit SET actor = 'x'"); err == nil {
		t.Error("audit is mutable")
	}
	if n := h.count("vendor_audit", "action = 'rate.publish'"); n != 1 {
		t.Errorf("publish audit rows: %d", n)
	}
}

type fakeFwd struct {
	got []Rate
	err error
}

func (f *fakeFwd) Forward(_ context.Context, r Rate) error { f.got = append(f.got, r); return f.err }

func TestForwardingNeverUndoesAStoredRate(t *testing.T) {
	h := newHarness(t)
	f := &fakeFwd{}
	h.svc.Forwarder = f
	r, fwdErr, err := h.svc.PublishRate(context.Background(), "op", Gold, 7_000_000, nil)
	if err != nil || fwdErr != nil || len(f.got) != 1 || f.got[0].UUID != r.UUID {
		t.Fatalf("%v %v %+v", err, fwdErr, f.got)
	}
	f.err = errors.New("down")
	_, fwdErr, err = h.svc.PublishRate(context.Background(), "op", Gold, 7_100_000, nil)
	if err != nil || fwdErr == nil {
		t.Fatalf("want stored with forward error, got %v %v", err, fwdErr)
	}
	if n := h.count("vendor_rates", "true"); n != 2 {
		t.Fatalf("rows %d", n)
	}
}

func TestHTTPForwarder(t *testing.T) {
	var calls atomic.Int32
	var token, ctype string
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		token, ctype = r.Header.Get("X-Internal-Token"), r.Header.Get("Content-Type")
		body = make([]byte, r.ContentLength)
		_, _ = r.Body.Read(body)
		if r.URL.Path != "/internal/rates" || r.Method != "POST" {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer srv.Close()
	rate := Rate{Metal: Gold, RatePaiseG: 7_500_000, AsOf: time.Unix(1700000000, 0).UTC()}
	f := HTTPForwarder{URL: srv.URL, Token: "tok"}
	if err := f.Forward(context.Background(), rate); err != nil {
		t.Fatal(err)
	}
	if token != "tok" || ctype != "application/json" || string(body) != `{"as_of":"2023-11-14T22:13:20Z","metal":"gold","rate_paise_g":7500000}` {
		t.Fatalf("%q %q %s", token, ctype, body)
	}
	if err := (HTTPForwarder{URL: srv.URL + "/wrong", Token: "tok"}).Forward(context.Background(), rate); err == nil {
		t.Fatal("non 2xx must be an error")
	}
	if err := (HTTPForwarder{URL: "http://127.0.0.1:1", Token: "t"}).Forward(context.Background(), rate); err == nil {
		t.Fatal("unreachable must be an error")
	}
	if err := (HTTPForwarder{URL: "://bad"}).Forward(context.Background(), rate); err == nil {
		t.Fatal("bad url must be an error")
	}
}
