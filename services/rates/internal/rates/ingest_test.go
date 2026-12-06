package rates

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

type capture struct {
	mu    sync.Mutex
	rates []Rate
}

func (c *capture) Publish(_ context.Context, r Rate, _ Market) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rates = append(c.rates, r)
}

func newStore(t *testing.T) (RedisStore, *miniredis.Miniredis) {
	t.Helper()
	mr := miniredis.RunT(t)
	rc := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rc.Close() })
	return RedisStore{Client: rc}, mr
}

func TestRateValidate(t *testing.T) {
	now := time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		r    Rate
		want error
	}{
		{"ok gold", Rate{Gold, 7_500_000, now}, nil},
		{"ok silver", Rate{Silver, 9_000, now}, nil},
		{"small clock skew ok", Rate{Gold, 100, now.Add(3 * time.Second)}, nil},
		{"unknown metal", Rate{"copper", 100, now}, ErrBadMetal},
		{"empty metal", Rate{"", 100, now}, ErrBadMetal},
		{"zero rate", Rate{Gold, 0, now}, ErrBadRate},
		{"negative rate", Rate{Gold, -5, now}, ErrBadRate},
		{"absurd rate", Rate{Gold, maxRatePaiseG + 1, now}, ErrBadRate},
		{"future", Rate{Gold, 100, now.Add(time.Minute)}, ErrBadTime},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := c.r.Validate(now); !errors.Is(err, c.want) {
				t.Fatalf("got %v want %v", err, c.want)
			}
		})
	}
}

func TestIngest(t *testing.T) {
	ctx := context.Background()
	store, _ := newStore(t)
	now := ist(t, "2026-12-07 12:00")
	cap := &capture{}
	ing := &Ingestor{Store: store, Cal: DefaultCalendar(), Pub: cap, Now: func() time.Time { return now }}

	if err := ing.Ingest(ctx, Rate{Gold, 7_500_000, now.Add(-2 * time.Second)}); err != nil {
		t.Fatal(err)
	}
	got, ok, err := store.Latest(ctx, Gold)
	if err != nil || !ok || got.RatePaiseG != 7_500_000 {
		t.Fatalf("stored %+v ok=%v err=%v", got, ok, err)
	}
	// Same timestamp again is an idempotent retry.
	if err := ing.Ingest(ctx, Rate{Gold, 7_500_000, now.Add(-2 * time.Second)}); err != nil {
		t.Fatalf("retry: %v", err)
	}
	// An older rate must not roll the price back.
	err = ing.Ingest(ctx, Rate{Gold, 7_400_000, now.Add(-10 * time.Second)})
	if !errors.Is(err, ErrOlder) {
		t.Fatalf("older: %v", err)
	}
	got, _, _ = store.Latest(ctx, Gold)
	if got.RatePaiseG != 7_500_000 {
		t.Fatalf("older rate overwrote the store: %+v", got)
	}
	// A newer one wins.
	if err := ing.Ingest(ctx, Rate{Gold, 7_510_000, now}); err != nil {
		t.Fatal(err)
	}
	got, _, _ = store.Latest(ctx, Gold)
	if got.RatePaiseG != 7_510_000 {
		t.Fatalf("newer not stored: %+v", got)
	}
	// Invalid input never reaches the store or the publisher.
	before := len(cap.rates)
	if err := ing.Ingest(ctx, Rate{Gold, -1, now}); !errors.Is(err, ErrBadRate) {
		t.Fatalf("invalid: %v", err)
	}
	if len(cap.rates) != before {
		t.Fatal("invalid rate was published")
	}
	if len(cap.rates) != 3 {
		t.Fatalf("published %d, want 3", len(cap.rates))
	}
	// Metals are independent.
	if _, ok, _ := store.Latest(ctx, Silver); ok {
		t.Fatal("silver should be empty")
	}
}

func TestIngestDefaultsAsOfToNow(t *testing.T) {
	ctx := context.Background()
	store, _ := newStore(t)
	now := ist(t, "2026-12-07 12:00")
	ing := &Ingestor{Store: store, Cal: DefaultCalendar(), Now: func() time.Time { return now }}
	if err := ing.Ingest(ctx, Rate{Metal: Silver, RatePaiseG: 9000}); err != nil {
		t.Fatal(err)
	}
	r, _, _ := store.Latest(ctx, Silver)
	if !r.AsOf.Equal(now) {
		t.Fatalf("as_of = %v want %v", r.AsOf, now)
	}
}

func TestIngestWhileMarketClosedStillStoresAndFlagsClosed(t *testing.T) {
	ctx := context.Background()
	store, mr := newStore(t)
	now := ist(t, "2026-12-12 12:00") // Saturday
	ing := &Ingestor{Store: store, Cal: DefaultCalendar(), Now: func() time.Time { return now }}
	if err := ing.Ingest(ctx, Rate{Gold, 7_500_000, now}); err != nil {
		t.Fatal(err)
	}
	raw, err := mr.Get(KeyMarket)
	if err != nil || raw == "" {
		t.Fatalf("market key: %q %v", raw, err)
	}
	m, err := ing.MarketNow(ctx)
	if err != nil || m.Open || m.Reason != "weekend" {
		t.Fatalf("market %+v err %v", m, err)
	}
}

func TestRuntimeHolidayFromRedis(t *testing.T) {
	ctx := context.Background()
	store, mr := newStore(t)
	mr.SAdd(KeyHolidays, "2026-12-07")
	now := ist(t, "2026-12-07 12:00")
	ing := &Ingestor{Store: store, Cal: DefaultCalendar(), Now: func() time.Time { return now }}
	m, err := ing.MarketNow(ctx)
	if err != nil || m.Open || m.Reason != "holiday" {
		t.Fatalf("market %+v err %v", m, err)
	}
}

func TestMarketKeyExpires(t *testing.T) {
	ctx := context.Background()
	store, mr := newStore(t)
	store.MarketTTL = 30 * time.Second
	if err := store.SaveMarket(ctx, Market{Open: true, Reason: "open"}); err != nil {
		t.Fatal(err)
	}
	mr.FastForward(31 * time.Second)
	if mr.Exists(KeyMarket) {
		t.Fatal("market state must expire so a dead service stops dynamic trading")
	}
}
