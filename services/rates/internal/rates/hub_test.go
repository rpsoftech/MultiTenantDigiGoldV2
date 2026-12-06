package rates

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	sio "github.com/zishang520/socket.io/clients/socket/v3"
	"github.com/zishang520/socket.io/clients/engine/v3/transports"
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
	srv := httptest.NewServer(HTTP{Ingestor: &Ingestor{Store: store, Cal: cal, Pub: hub, Now: clk.Now}, Hub: hub}.Handler())
	t.Cleanup(func() { srv.Close(); hub.Close() })
	return &env{hub: hub, ing: &Ingestor{Store: store, Cal: cal, Pub: hub, Now: clk.Now}, store: store, clk: clk, url: srv.URL}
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
	opts := sio.DefaultOptions()
	opts.SetForceNew(true)
	opts.SetTransports(types.NewSet(transports.WebSocket))
	opts.SetAutoConnect(false) // register handlers first so the snapshot cannot be missed
	if tenant != "" {
		opts.SetAuth(map[string]any{"tenant": tenant})
	}
	s, err := sio.Connect(e.url, opts)
	if err != nil {
		t.Fatal(err)
	}
	c := &client{s: s, events: make(chan ev, 64)}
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
	t.Cleanup(func() { s.Disconnect() })
	return c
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
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			hs := struct{ Headers map[string]any }{c.headers}
			if got := hostOfHeaders(hs.Headers); got != c.want {
				t.Fatalf("got %q want %q", got, c.want)
			}
		})
	}
}
