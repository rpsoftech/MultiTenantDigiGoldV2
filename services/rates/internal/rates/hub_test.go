package rates

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/zishang520/socket.io/clients/engine/v3/transports"
	sio "github.com/zishang520/socket.io/clients/socket/v3"
	"github.com/zishang520/socket.io/v3/pkg/types"
)

const (
	tenantA = "11111111-1111-1111-1111-111111111111"
	tenantB = "22222222-2222-2222-2222-222222222222"
	tenantS = "33333333-3333-3333-3333-333333333333"
	tenantL = "44444444-4444-4444-4444-444444444444"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Set(t time.Time) { c.mu.Lock(); defer c.mu.Unlock(); c.t = t }

type env struct {
	hub   *Hub
	ing   *Ingestor
	store RedisStore
	clk   *clock
	url   string
}

func newEnv(t *testing.T, at string) *env {
	t.Helper()
	store, _ := newStore(t)
	clk := &clock{t: ist(t, at)}
	cal := DefaultCalendar()
	hub := NewHub(&Hub{
		Tenants: fakeTenants{
			byUUID: map[string]Tenant{
				tenantA: {tenantA, "active"}, tenantB: {tenantB, "active"},
				tenantS: {tenantS, "suspended"}, tenantL: {tenantL, "lapsed"},
			},
			byDomain: map[string]Tenant{"shop-a.example.test": {tenantA, "active"}},
		},
		Pricer: &markupPricer{markup: map[string]int64{tenantA: 100, tenantB: 5000, tenantL: 1}},
		Store:  store, Cal: cal, MaxAge: 30 * time.Second, Now: clk.Now,
	})
	e := &env{hub: hub, ing: &Ingestor{Store: store, Cal: cal, Pub: hub, Now: clk.Now}, store: store, clk: clk}
	srv := httptest.NewServer(HTTP{Ingestor: e.ing, Hub: hub}.Handler())
	t.Cleanup(func() { srv.Close(); hub.Close() })
	e.url = srv.URL
	return e
}

// client collects events by name.
type client struct {
	s      *sio.Socket
	events chan ev
}

type ev struct {
	name string
	data map[string]any
}

func (e *env) connect(t *testing.T, tenant string) *client {
	t.Helper()
	return e.connectWith(t, tenant, nil)
}

// connectWith connects with extra handshake headers, as a browser or a proxy would send them.
func (e *env) connectWith(t *testing.T, tenant string, headers http.Header) *client {
	t.Helper()
	return e.connectURL(t, e.url, tenant, headers)
}

func (e *env) connectURL(t *testing.T, target, tenant string, headers http.Header) *client {
	t.Helper()
	opts := sio.DefaultOptions()
	if headers != nil {
		opts.SetExtraHeaders(headers)
	}
	opts.SetForceNew(true)
	opts.SetTransports(types.NewSet(transports.WebSocket))
	opts.SetAutoConnect(false) // register handlers first so the snapshot cannot be missed
	if tenant != "" {
		opts.SetAuth(map[string]any{"tenant": tenant})
	}
	s, err := sio.Connect(target, opts)
	if err != nil {
		t.Fatal(err)
	}
	c := &client{s: s, events: make(chan ev, 64)}
	var settled atomic.Bool // a connect or a connect_error arrived: the handshake did not get lost
	for _, n := range []string{"connect", "connect_error"} {
		s.On(types.EventName(n), func(...any) { settled.Store(true) })
	}
	for _, name := range []string{EventSnapshot, EventTick, EventStale, EventMarket, "connect_error"} {
		name := name
		s.On(types.EventName(name), func(args ...any) {
			d := map[string]any{}
			if len(args) > 0 {
				// Round trip through JSON so every payload shape compares the same way.
				b, _ := json.Marshal(args[0])
				_ = json.Unmarshal(b, &d)
			}
			c.events <- ev{name, d}
		})
	}
	s.Connect()
	stop, done := make(chan struct{}), make(chan struct{})
	go func() { defer close(done); retryLostHandshake(sioDialer{s}, &settled, stop, 750*time.Millisecond) }()
	// Wait for the retry loop to end before disconnecting, so a redial cannot race with the teardown.
	t.Cleanup(func() { close(stop); <-done; s.Disconnect() })
	return c
}

type dialer interface {
	connected() bool
	redial()
}

type sioDialer struct{ s *sio.Socket }

func (d sioDialer) connected() bool { return d.s.Connected() }
func (d sioDialer) redial()         { d.s.Disconnect(); d.s.Connect() }

// retryLostHandshake reconnects when a connection attempt gets no answer at all. The Socket.IO server library
// sends the engine open packet before it listens for the first Socket.IO packet, so on a busy machine the
// client's connect packet can arrive too early and be dropped; the attempt then stalls until the server's connect
// timeout. Hub code is not involved: it never sees such a connection. Real clients recover through their own
// reconnect, the tests do the same here and still assert on what the hub does with a connection that arrives.
func retryLostHandshake(d dialer, settled *atomic.Bool, stop <-chan struct{}, wait time.Duration) {
	for range 8 {
		select {
		case <-stop:
			return
		case <-time.After(wait):
		}
		if settled.Load() || d.connected() {
			return
		}
		d.redial()
	}
}

func (c *client) expect(t *testing.T, name string) map[string]any {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case e := <-c.events:
			if e.name == name {
				return e.data
			}
			if e.name == "connect_error" {
				t.Fatalf("connect_error while waiting for %s: %v", name, e.data)
			}
		case <-deadline:
			t.Fatalf("timed out waiting for %s", name)
		}
	}
}

func (c *client) expectNone(t *testing.T, name string, wait time.Duration) {
	t.Helper()
	deadline := time.After(wait)
	for {
		select {
		case e := <-c.events:
			if e.name == name {
				t.Fatalf("unexpected %s: %v", name, e.data)
			}
		case <-deadline:
			return
		}
	}
}

func waitRooms(t *testing.T, h *Hub, want map[string]int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got := h.Rooms()
		if len(got) == len(want) {
			same := true
			for k, v := range want {
				if got[k] != v {
					same = false
				}
			}
			if same {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("rooms = %v, want %v", h.Rooms(), want)
}

func displayRate(t *testing.T, p map[string]any) float64 {
	t.Helper()
	d, ok := p["display"].(map[string]any)
	if !ok {
		t.Fatalf("no display price in %v", p)
	}
	return d["rate_paise_g"].(float64)
}

func TestRoomIsolationPerTenant(t *testing.T) {
	e := newEnv(t, "2026-12-07 12:00")
	a, b := e.connect(t, tenantA), e.connect(t, tenantB)
	a.expect(t, EventSnapshot)
	b.expect(t, EventSnapshot)
	waitRooms(t, e.hub, map[string]int{tenantA: 1, tenantB: 1})

	if err := e.ing.Ingest(context.Background(), Rate{Gold, 7_500_000, e.clk.Now()}); err != nil {
		t.Fatal(err)
	}
	pa, pb := a.expect(t, EventTick), b.expect(t, EventTick)
	if pa["rate_paise_g"].(float64) != 7_500_000 || pb["rate_paise_g"].(float64) != 7_500_000 {
		t.Fatalf("vendor rate wrong: %v %v", pa, pb)
	}
	// Each tenant sees only its own display price.
	if displayRate(t, pa) != 7_500_100 || displayRate(t, pb) != 7_505_000 {
		t.Fatalf("display prices leaked between tenants: a=%v b=%v", pa, pb)
	}
	a.expectNone(t, EventTick, 200*time.Millisecond)
	b.expectNone(t, EventTick, 200*time.Millisecond)
}

type fakeDialer struct {
	mu       sync.Mutex
	connects int
	okOnTry  int // the connect call that finally gets through
	isUp     bool
}

func (f *fakeDialer) redial() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.connects++
	f.isUp = f.connects >= f.okOnTry
}
func (f *fakeDialer) connected() bool { f.mu.Lock(); defer f.mu.Unlock(); return f.isUp }

func TestLostHandshakeIsRetried(t *testing.T) {
	// The first two attempts get no answer at all; the helper must try again until one gets through, and stop then.
	f := &fakeDialer{okOnTry: 3}
	var settled atomic.Bool
	done := make(chan struct{})
	go func() { retryLostHandshake(f, &settled, make(chan struct{}), 10*time.Millisecond); close(done) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("retry helper did not finish")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.connects != 3 || !f.isUp {
		t.Fatalf("connects = %d connected = %v, want 3 true", f.connects, f.isUp)
	}
}

func TestSettledHandshakeIsNotRetried(t *testing.T) {
	// A connect_error is an answer: a rejected tenant must not be dialled again.
	f := &fakeDialer{okOnTry: 99}
	var settled atomic.Bool
	settled.Store(true)
	retryLostHandshake(f, &settled, make(chan struct{}), 10*time.Millisecond)
	if f.connects != 0 {
		t.Fatalf("redialled %d times after an answer", f.connects)
	}
}

func TestNoRoomNoDelivery(t *testing.T) {
	// A tenant with nobody connected gets no work done and no one else receives its price.
	e := newEnv(t, "2026-12-07 12:00")
	a := e.connect(t, tenantA)
	a.expect(t, EventSnapshot)
	waitRooms(t, e.hub, map[string]int{tenantA: 1})
	if _, ok := e.hub.Rooms()[tenantB]; ok {
		t.Fatal("tenant B has a room without a client")
	}
	_ = e.ing.Ingest(context.Background(), Rate{Silver, 9_000, e.clk.Now()})
	p := a.expect(t, EventTick)
	if displayRate(t, p) != 9_100 {
		t.Fatalf("got %v", p)
	}
}

func TestSnapshotOnConnect(t *testing.T) {
	e := newEnv(t, "2026-12-07 12:00")
	now := e.clk.Now()
	_ = e.ing.Ingest(context.Background(), Rate{Gold, 7_500_000, now})
	_ = e.ing.Ingest(context.Background(), Rate{Silver, 9_000, now})
	a := e.connect(t, tenantA)
	snap := a.expect(t, EventSnapshot)
	list := snap["rates"].([]any)
	if len(list) != 2 {
		t.Fatalf("snapshot rates: %v", snap)
	}
	if m := snap["market"].(map[string]any); m["open"] != true {
		t.Fatalf("market: %v", m)
	}
	first := list[0].(map[string]any)
	if first["metal"] != "gold" || first["stale"] != false || displayRate(t, first) != 7_500_100 {
		t.Fatalf("gold payload: %v", first)
	}
}

func TestSnapshotEmptyBeforeAnyRate(t *testing.T) {
	e := newEnv(t, "2026-12-07 12:00")
	snap := e.connect(t, tenantA).expect(t, EventSnapshot)
	if len(snap["rates"].([]any)) != 0 {
		t.Fatalf("expected no rates: %v", snap)
	}
}

func TestUnknownAndSuspendedTenantsRejected(t *testing.T) {
	e := newEnv(t, "2026-12-07 12:00")
	for name, tenant := range map[string]string{
		"unknown":   "99999999-9999-9999-9999-999999999999",
		"suspended": tenantS,
		"none":      "",
	} {
		t.Run(name, func(t *testing.T) {
			c := e.connect(t, tenant)
			deadline := time.After(5 * time.Second)
			for {
				select {
				case ev := <-c.events:
					if ev.name == "connect_error" {
						return
					}
					if ev.name == EventSnapshot {
						t.Fatal("rejected tenant received a snapshot")
					}
				case <-deadline:
					t.Fatal("no connect_error")
				}
			}
		})
	}
	if len(e.hub.Rooms()) != 0 {
		t.Fatalf("rejected clients created rooms: %v", e.hub.Rooms())
	}
}

func TestLapsedTenantStillReadsRates(t *testing.T) {
	e := newEnv(t, "2026-12-07 12:00")
	c := e.connect(t, tenantL)
	c.expect(t, EventSnapshot)
}

func TestStaleRateWhileMarketOpen(t *testing.T) {
	e := newEnv(t, "2026-12-07 12:00")
	ctx := context.Background()
	a := e.connect(t, tenantA)
	a.expect(t, EventSnapshot)
	waitRooms(t, e.hub, map[string]int{tenantA: 1})
	_ = e.ing.Ingest(ctx, Rate{Gold, 7_500_000, e.clk.Now()})
	a.expect(t, EventTick)

	e.hub.Maintain(ctx)
	a.expectNone(t, EventStale, 150*time.Millisecond) // fresh

	e.clk.Set(e.clk.Now().Add(31 * time.Second))
	e.hub.Maintain(ctx)
	st := a.expect(t, EventStale)
	if st["metal"] != "gold" {
		t.Fatalf("stale payload: %v", st)
	}
	// Flagged once, not on every pass.
	e.hub.Maintain(ctx)
	a.expectNone(t, EventStale, 150*time.Millisecond)

	// A late joiner is told the rate is stale.
	b := e.connect(t, tenantB)
	snap := b.expect(t, EventSnapshot)
	if snap["rates"].([]any)[0].(map[string]any)["stale"] != true {
		t.Fatalf("snapshot should flag stale: %v", snap)
	}

	// A fresh rate clears it and re-arms the watchdog.
	_ = e.ing.Ingest(ctx, Rate{Gold, 7_510_000, e.clk.Now()})
	tick := a.expect(t, EventTick)
	if tick["stale"] != false {
		t.Fatalf("fresh tick still stale: %v", tick)
	}
	e.clk.Set(e.clk.Now().Add(45 * time.Second))
	e.hub.Maintain(ctx)
	a.expect(t, EventStale)
}

func TestOldRateIsNotStaleWhenMarketClosed(t *testing.T) {
	e := newEnv(t, "2026-12-11 23:00") // Friday night, still open
	ctx := context.Background()
	_ = e.ing.Ingest(ctx, Rate{Gold, 7_500_000, e.clk.Now()})
	e.clk.Set(ist(t, "2026-12-12 10:00")) // Saturday, rate is 11 hours old
	a := e.connect(t, tenantA)
	snap := a.expect(t, EventSnapshot)
	m := snap["market"].(map[string]any)
	if m["open"] != false || m["reason"] != "weekend" {
		t.Fatalf("market: %v", m)
	}
	if snap["rates"].([]any)[0].(map[string]any)["stale"] != false {
		t.Fatalf("closed market must not report stale: %v", snap)
	}
	e.hub.Maintain(context.Background())
	a.expectNone(t, EventStale, 150*time.Millisecond)
}

func TestMarketCloseAndOpenAreBroadcast(t *testing.T) {
	e := newEnv(t, "2026-12-07 23:00")
	ctx := context.Background()
	a := e.connect(t, tenantA)
	a.expect(t, EventSnapshot)
	e.hub.Maintain(ctx) // first pass only records the state
	a.expectNone(t, EventMarket, 100*time.Millisecond)

	e.clk.Set(ist(t, "2026-12-07 23:31"))
	e.hub.Maintain(ctx)
	m := a.expect(t, EventMarket)
	if m["open"] != false || m["reason"] != "after_hours" || m["next_open"] == nil {
		t.Fatalf("close: %v", m)
	}
	e.hub.Maintain(ctx)
	a.expectNone(t, EventMarket, 100*time.Millisecond) // no repeat

	e.clk.Set(ist(t, "2026-12-08 09:01"))
	e.hub.Maintain(ctx)
	if m := a.expect(t, EventMarket); m["open"] != true {
		t.Fatalf("open: %v", m)
	}
}

func TestMaintainWritesMarketStateForTheAPI(t *testing.T) {
	e := newEnv(t, "2026-12-12 12:00")
	e.hub.Maintain(context.Background())
	raw, err := e.store.Client.Get(context.Background(), KeyMarket).Result()
	if err != nil || !strings.Contains(raw, `"open":false`) {
		t.Fatalf("market key %q err %v", raw, err)
	}
}

func TestReconnectGetsFreshSnapshot(t *testing.T) {
	e := newEnv(t, "2026-12-07 12:00")
	ctx := context.Background()
	a := e.connect(t, tenantA)
	a.expect(t, EventSnapshot)
	waitRooms(t, e.hub, map[string]int{tenantA: 1})
	_ = e.ing.Ingest(ctx, Rate{Gold, 7_500_000, e.clk.Now()})
	a.expect(t, EventTick)

	a.s.Disconnect()
	waitRooms(t, e.hub, map[string]int{}) // room is cleaned up when the last client leaves

	// The rate moves while the client is away. It misses that tick.
	e.clk.Set(e.clk.Now().Add(2 * time.Second))
	_ = e.ing.Ingest(ctx, Rate{Gold, 7_520_000, e.clk.Now()})

	a.s.Connect()
	snap := a.expect(t, EventSnapshot)
	got := snap["rates"].([]any)[0].(map[string]any)
	if got["rate_paise_g"].(float64) != 7_520_000 {
		t.Fatalf("reconnect did not catch up: %v", got)
	}
	waitRooms(t, e.hub, map[string]int{tenantA: 1})
}

func TestTwoClientsOneTenantCountAndLeave(t *testing.T) {
	e := newEnv(t, "2026-12-07 12:00")
	c1, c2 := e.connect(t, tenantA), e.connect(t, tenantA)
	c1.expect(t, EventSnapshot)
	c2.expect(t, EventSnapshot)
	waitRooms(t, e.hub, map[string]int{tenantA: 2})
	c1.s.Disconnect()
	waitRooms(t, e.hub, map[string]int{tenantA: 1})
}

func TestHostOf(t *testing.T) {
	cases := []struct {
		name    string
		headers map[string]any
		want    string
	}{
		{"forwarded host wins", map[string]any{"X-Forwarded-Host": "Shop-A.example.test", "Host": "internal:8081"}, "shop-a.example.test"},
		{"host with port", map[string]any{"Host": "shop-a.example.test:8443"}, "shop-a.example.test"},
		{"origin fallback", map[string]any{"Origin": "https://shop-a.example.test"}, "shop-a.example.test"},
		{"forwarded list takes first", map[string]any{"X-Forwarded-Host": "shop-a.example.test, proxy.local"}, "shop-a.example.test"},
		{"none", map[string]any{}, ""},
		{"forwarded ipv6 literal keeps its brackets", map[string]any{"X-Forwarded-Host": "[::1]:8443"}, "[::1]"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			hs := struct{ Headers map[string]any }{c.headers}
			if got := hostOfHeaders(hs.Headers, "", true); got != c.want {
				t.Fatalf("got %q want %q", got, c.want)
			}
		})
	}
}

// Without a trusted proxy a client could name any tenant's domain in X-Forwarded-Host, so the header is ignored.
func TestHostOfIgnoresForwardedHostUnlessProxyIsTrusted(t *testing.T) {
	headers := map[string]any{"X-Forwarded-Host": "victim.example.test", "Host": "shop-a.example.test"}
	if got := hostOfHeaders(headers, "", false); got != "shop-a.example.test" {
		t.Fatalf("untrusted: got %q", got)
	}
	if got := hostOfHeaders(headers, "", true); got != "victim.example.test" {
		t.Fatalf("trusted: got %q", got)
	}
	// The request's own Host is used when the header map has none, as Go never puts Host there.
	if got := hostOfHeaders(map[string]any{}, "Shop-A.example.test:8443", false); got != "shop-a.example.test" {
		t.Fatalf("request host: got %q", got)
	}
	if got := hostOfHeaders(map[string]any{"X-Forwarded-Host": "victim.example.test"}, "shop-a.example.test", false); got != "shop-a.example.test" {
		t.Fatalf("untrusted forwarded with request host: got %q", got)
	}
	// Untrusted and no Host: fall back to Origin, never to the forwarded header.
	if got := hostOfHeaders(map[string]any{"X-Forwarded-Host": "victim.example.test"}, "", false); got != "" {
		t.Fatalf("untrusted, no host: got %q", got)
	}
}

// A web client names no tenant: the hub resolves it from the Host the proxy forwards, end to end over a real socket.
func TestWebClientIsIdentifiedByHost(t *testing.T) {
	e := newEnv(t, "2026-12-07 12:00")
	target, _ := url.Parse(e.url)
	proxyFor := func(host string) string {
		p := httptest.NewServer(&httputil.ReverseProxy{Director: func(r *http.Request) {
			r.URL.Scheme, r.URL.Host, r.Host = target.Scheme, target.Host, host
		}})
		t.Cleanup(p.Close)
		return p.URL
	}
	good := e.connectURL(t, proxyFor("shop-a.example.test:443"), "", nil)
	good.expect(t, EventSnapshot)
	waitRooms(t, e.hub, map[string]int{tenantA: 1})
	bad := e.connectURL(t, proxyFor("nobody.example.test"), "", nil)
	bad.expect(t, "connect_error")
	waitRooms(t, e.hub, map[string]int{tenantA: 1})
}

func TestForwardedHostIsHonouredOnlyBehindATrustedProxy(t *testing.T) {
	hdr := http.Header{"X-Forwarded-Host": {"shop-a.example.test"}}

	e := newEnv(t, "2026-12-07 12:00")
	spoof := e.connectWith(t, "", hdr)
	spoof.expect(t, "connect_error")
	if len(e.hub.Rooms()) != 0 {
		t.Fatalf("spoofed header opened a room: %v", e.hub.Rooms())
	}

	e2 := newEnv(t, "2026-12-07 12:00")
	e2.hub.TrustProxy = true
	ok := e2.connectWith(t, "", hdr)
	ok.expect(t, EventSnapshot)
	waitRooms(t, e2.hub, map[string]int{tenantA: 1})
}

// A rate that went stale before the close must be flagged again after the next open.
func TestStaleWatchdogRearmsAfterMarketCloseAndReopen(t *testing.T) {
	e := newEnv(t, "2026-12-07 12:00")
	ctx := context.Background()
	a := e.connect(t, tenantA)
	a.expect(t, EventSnapshot)
	waitRooms(t, e.hub, map[string]int{tenantA: 1})
	_ = e.ing.Ingest(ctx, Rate{Gold, 7_500_000, e.clk.Now()})
	a.expect(t, EventTick)

	e.clk.Set(e.clk.Now().Add(31 * time.Second))
	e.hub.Maintain(ctx)
	a.expect(t, EventStale)

	// Market closes for the night with the rate still stale: nothing is flagged, the flag is cleared.
	e.clk.Set(ist(t, "2026-12-07 23:45"))
	e.hub.Maintain(ctx)
	a.expect(t, EventMarket)
	a.expectNone(t, EventStale, 150*time.Millisecond)

	// Next morning the market opens and the overnight rate is stale: flagged again.
	e.clk.Set(ist(t, "2026-12-08 09:05"))
	e.hub.Maintain(ctx)
	if m := a.expect(t, EventMarket); m["open"] != true {
		t.Fatalf("open: %v", m)
	}
	if st := a.expect(t, EventStale); st["metal"] != "gold" {
		t.Fatalf("stale after reopen: %v", st)
	}
}

type failingMarketStore struct {
	RedisStore
	err error
}

func (f failingMarketStore) SaveMarket(context.Context, Market) error { return f.err }

func TestMaintainLogsASaveMarketFailure(t *testing.T) {
	store, _ := newStore(t)
	var buf syncBuffer
	hub := NewHub(&Hub{
		Tenants: fakeTenants{}, Store: failingMarketStore{RedisStore: store, err: errors.New("redis down")},
		Cal: DefaultCalendar(), Log: slog.New(slog.NewTextHandler(&buf, nil)),
		Now: func() time.Time { return ist(t, "2026-12-07 12:00") },
	})
	t.Cleanup(hub.Close)
	hub.Maintain(context.Background())
	out := buf.String()
	if !strings.Contains(out, "save market state") || !strings.Contains(out, "redis down") {
		t.Fatalf("failure not logged: %q", out)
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
func (s *syncBuffer) String() string { s.mu.Lock(); defer s.mu.Unlock(); return s.b.String() }
