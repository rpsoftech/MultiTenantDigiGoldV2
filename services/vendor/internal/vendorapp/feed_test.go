package vendorapp

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type feedFunc func(ctx context.Context, emit func(FeedRate)) error

func (f feedFunc) Run(ctx context.Context, emit func(FeedRate)) error { return f(ctx, emit) }

func TestRateFeedSetting(t *testing.T) {
	good := map[string]string{"DATABASE_URL": "postgres://x", "VENDOR_SECRET_KEY": base64.StdEncoding.EncodeToString(make([]byte, 32))}
	load := func(feed, env string) (Config, error) {
		return LoadConfig(func(k string) string {
			switch k {
			case "VENDOR_RATE_FEED":
				return feed
			case "APP_ENV":
				return env
			}
			return good[k]
		})
	}
	if c, err := load("", "production"); err != nil || c.RateFeed != nil {
		t.Fatalf("no setting must mean no feed: %v %v", c.RateFeed, err)
	}
	for _, env := range []string{"local", "staging", ""} {
		c, err := load(" Fake ", env)
		if _, ok := c.RateFeed.(*FakeFeed); err != nil || !ok || c.RateFeedName != "fake" {
			t.Fatalf("fake feed on %q: %T %v", env, c.RateFeed, err)
		}
	}
	for _, c := range []struct{ feed, env string }{{"fake", "production"}, {"fake", "Production"}, {"nosuch", "local"}} {
		if _, err := load(c.feed, c.env); err == nil || !strings.Contains(err.Error(), "VENDOR_RATE_FEED") {
			t.Errorf("%q on %q: got %v, want a start error", c.feed, c.env, err)
		}
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

// delays returns the pause named by each reconnect message, in order.
func (s *syncBuffer) delays(t *testing.T) (out []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, line := range strings.Split(strings.TrimSpace(s.b.String()), "\n") {
		var l struct {
			In string `json:"in"`
		}
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			t.Fatalf("log line %q: %v", line, err)
		}
		if l.In != "" {
			out = append(out, l.In)
		}
	}
	return out
}

func TestFeedRunnerReconnectsWithBackoffAndStops(t *testing.T) {
	var calls atomic.Int32
	blocked := make(chan struct{})
	// Fails four times (one of them a panic), delivers a rate, delivers only a refused one, then stays connected.
	feed := feedFunc(func(ctx context.Context, emit func(FeedRate)) error {
		switch calls.Add(1) {
		case 2:
			panic("adapter bug")
		case 5:
			emit(FeedRate{Metal: Gold, RatePaiseG: 720_000})
		case 6:
			emit(FeedRate{Metal: "copper", RatePaiseG: 1}) // refused: no reason to connect again at once
		case 7:
			close(blocked)
			<-ctx.Done()
			return ctx.Err()
		}
		return errors.New("connection reset")
	})
	logs := &syncBuffer{}
	r := &FeedRunner{Name: "test", Feed: feed, Service: newHarness(t).svc, Log: slog.New(slog.NewJSONHandler(logs, nil)),
		MinDelay: 2 * time.Millisecond, MaxDelay: 8 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx) }()
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		t.Fatalf("only %d connections", calls.Load())
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the runner did not stop")
	}
	if got, want := strings.Join(logs.delays(t), " "), "2ms 4ms 8ms 8ms 2ms 4ms"; got != want {
		t.Fatalf("pauses %q, want %q", got, want)
	}

	// Cancelled while waiting to connect again.
	r.MinDelay, r.MaxDelay = time.Hour, time.Hour
	r.Feed = feedFunc(func(context.Context, func(FeedRate)) error { return errors.New("down") })
	ctx, cancel = context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	done = make(chan struct{})
	go func() { defer close(done); r.Run(ctx) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the runner did not stop during the pause")
	}
}

// The newest as_of wins, whether the rate was typed or came from the feed.
func TestFeedAndTypedRates(t *testing.T) {
	h := newHarness(t)
	typed := h.rate(Gold, 7_500_000)
	r := &FeedRunner{Name: "test", Service: h.svc, Log: slog.New(slog.DiscardHandler)}
	latest := func() Rate {
		t.Helper()
		got, err := h.svc.LatestRate(context.Background(), Gold)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	r.publish(context.Background(), FeedRate{Metal: Gold, RatePaiseG: 7_000_000, AsOf: typed.AsOf.Add(-time.Second)})
	if got := latest(); got.RatePaiseG != 7_500_000 || got.PublishedBy != "test" {
		t.Fatalf("an older feed rate replaced the typed one: %+v", got)
	}
	r.publish(context.Background(), FeedRate{Metal: Gold, RatePaiseG: 7_100_000})
	if got := latest(); got.RatePaiseG != 7_100_000 || got.PublishedBy != "feed:test" {
		t.Fatalf("a newer feed rate did not win: %+v", got)
	}
}

// The feed drops: nothing new is forwarded and orders stop on the old rate. It comes back: both start again, in the
// same process.
func TestFeedDropsAndComesBack(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	var forwarded atomic.Int32
	rateService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/internal/rates" && r.Header.Get("X-Internal-Token") == "t" {
			forwarded.Add(1)
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	t.Cleanup(rateService.Close)
	h.svc.Forwarder = HTTPForwarder{URL: rateService.URL, Token: "t"}
	h.svc.RateMaxAge = time.Second
	feed := &FakeFeed{Every: 20 * time.Millisecond}
	r := &FeedRunner{Name: FakeFeedName, Feed: feed, Service: h.svc, Log: slog.New(slog.DiscardHandler),
		MinDelay: 10 * time.Millisecond, MaxDelay: 50 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); r.Run(ctx) }()
	defer func() { cancel(); <-done }()

	n := 0
	order := func() int {
		n++
		return h.call(a, "POST", "/v1/orders", OrderRequest{Metal: Gold, QuantityMg: 5}, idem("key-feed-"+strings.Repeat("x", n))).Status
	}
	until := func(what string, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(15 * time.Second); !ok(); time.Sleep(100 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("timed out waiting for " + what)
			}
		}
	}
	until("the first order", func() bool { return order() == http.StatusCreated })

	feed.SetDown(true)
	until("orders to stop", func() bool { return order() == http.StatusServiceUnavailable })
	stopped := forwarded.Load()
	time.Sleep(200 * time.Millisecond)
	if got := forwarded.Load(); got != stopped {
		t.Fatalf("forwarded %d rates while the feed was down", got-stopped)
	}

	feed.SetDown(false)
	until("orders to start again", func() bool { return order() == http.StatusCreated })
	if forwarded.Load() <= stopped {
		t.Fatal("no rate reached the rate service after the feed came back")
	}
}
