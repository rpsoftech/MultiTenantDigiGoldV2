package rates

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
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

func TestSaveIfNewer(t *testing.T) {
	ctx := context.Background()
	store, _ := newStore(t)
	base := ist(t, "2026-12-07 12:00")
	cases := []struct {
		name   string
		r      Rate
		stored bool
		want   int64
	}{
		{"first rate", Rate{Gold, 100, base}, true, 100},
		{"older loses", Rate{Gold, 90, base.Add(-time.Microsecond)}, false, 100},
		{"equal is a retry", Rate{Gold, 100, base}, true, 100},
		{"newer wins", Rate{Gold, 110, base.Add(time.Second)}, true, 110},
		{"other metal is independent", Rate{Silver, 5, base.Add(-time.Hour)}, true, 5},
	}
	for _, c := range cases {
		ok, err := store.SaveIfNewer(ctx, c.r)
		if err != nil || ok != c.stored {
			t.Fatalf("%s: stored=%v err=%v", c.name, ok, err)
		}
		got, _, _ := store.Latest(ctx, c.r.Metal)
		if got.RatePaiseG != c.want {
			t.Fatalf("%s: latest %d, want %d", c.name, got.RatePaiseG, c.want)
		}
	}
}

// Many ingests of the same metal in any order must leave the newest rate in the store.
func TestConcurrentIngestKeepsTheNewestRate(t *testing.T) {
	ctx := context.Background()
	store, _ := newStore(t)
	now := ist(t, "2026-12-07 12:00")
	cap := &capture{}
	ing := &Ingestor{Store: store, Cal: DefaultCalendar(), Pub: cap, Now: func() time.Time { return now }}

	const n = 60
	var wg sync.WaitGroup
	var older, accepted atomic.Int64
	start := make(chan struct{})
	for k := 0; k < n; k++ {
		wg.Add(1)
		go func(k int) {
			defer wg.Done()
			<-start
			// Rate k is stamped k seconds before now, so k=0 is the newest.
			err := ing.Ingest(ctx, Rate{Gold, int64(7_000_000 + 1000 - k), now.Add(-time.Duration(k) * time.Second)})
			switch {
			case err == nil:
				accepted.Add(1)
			case errors.Is(err, ErrOlder):
				older.Add(1)
			default:
				t.Errorf("ingest %d: %v", k, err)
			}
		}(k)
	}
	close(start)
	wg.Wait()
	got, ok, err := store.Latest(ctx, Gold)
	if err != nil || !ok {
		t.Fatalf("latest: %v %v", ok, err)
	}
	if !got.AsOf.Equal(now) || got.RatePaiseG != 7_001_000 {
		t.Fatalf("newest rate lost: %+v", got)
	}
	if accepted.Load()+older.Load() != n {
		t.Fatalf("accepted %d + older %d != %d", accepted.Load(), older.Load(), n)
	}
	if int64(len(cap.rates)) != accepted.Load() {
		t.Fatalf("published %d, accepted %d", len(cap.rates), accepted.Load())
	}
}

// A refused rate is neither stored nor published.
func TestOlderRateIsNotPublished(t *testing.T) {
	ctx := context.Background()
	store, _ := newStore(t)
	now := ist(t, "2026-12-07 12:00")
	cap := &capture{}
	ing := &Ingestor{Store: store, Cal: DefaultCalendar(), Pub: cap, Now: func() time.Time { return now }}
	if err := ing.Ingest(ctx, Rate{Gold, 7_500_000, now}); err != nil {
		t.Fatal(err)
	}
	if err := ing.Ingest(ctx, Rate{Gold, 7_400_000, now.Add(-time.Minute)}); !errors.Is(err, ErrOlder) {
		t.Fatalf("got %v", err)
	}
	if len(cap.rates) != 1 {
		t.Fatalf("published %d, want 1", len(cap.rates))
	}
}
