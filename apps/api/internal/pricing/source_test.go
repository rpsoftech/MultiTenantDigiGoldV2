package pricing

import (
	"context"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestRedisSourceReadsWhatTheRateServiceWrites(t *testing.T) {
	mr := miniredis.RunT(t)
	rc := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rc.Close() })
	src := RedisSource{Client: rc}
	ctx := context.Background()

	if _, ok, err := src.Vendor(ctx, Gold); ok || err != nil {
		t.Fatalf("empty cache: ok=%v err=%v", ok, err)
	}
	if _, ok, err := src.Market(ctx); ok || err != nil {
		t.Fatalf("empty market: ok=%v err=%v", ok, err)
	}

	// Exactly the JSON services/rates writes.
	mr.Set("rates:latest:gold", `{"metal":"gold","rate_paise_g":7500000,"as_of":"2026-12-07T06:29:55Z"}`)
	mr.Set("rates:market", `{"open":true,"reason":"open","updated_at":"2026-12-07T06:30:00Z"}`)
	v, ok, err := src.Vendor(ctx, Gold)
	if err != nil || !ok || v.RatePaiseG != 7_500_000 || !v.AsOf.Equal(time.Date(2026, 12, 7, 6, 29, 55, 0, time.UTC)) {
		t.Fatalf("vendor %+v ok=%v err=%v", v, ok, err)
	}
	m, ok, err := src.Market(ctx)
	if err != nil || !ok || !m.Open || m.Reason != "open" {
		t.Fatalf("market %+v ok=%v err=%v", m, ok, err)
	}
	if _, ok, _ := src.Vendor(ctx, Silver); ok {
		t.Fatal("silver should be empty")
	}
}

func TestRedisSourceBadData(t *testing.T) {
	mr := miniredis.RunT(t)
	rc := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rc.Close() })
	src := RedisSource{Client: rc}
	mr.Set("rates:latest:gold", `not json`)
	mr.Set("rates:market", `{`)
	if _, _, err := src.Vendor(context.Background(), Gold); err == nil {
		t.Fatal("bad rate json accepted")
	}
	if _, _, err := src.Market(context.Background()); err == nil {
		t.Fatal("bad market json accepted")
	}
	mr.Close()
	if _, _, err := src.Vendor(context.Background(), Gold); err == nil {
		t.Fatal("redis down not reported")
	}
}

func TestMarketStateExpiresWithTheService(t *testing.T) {
	mr := miniredis.RunT(t)
	rc := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rc.Close() })
	mr.Set("rates:market", `{"open":true,"reason":"open"}`)
	mr.SetTTL("rates:market", 90*time.Second)
	mr.FastForward(91 * time.Second)
	if _, ok, _ := (RedisSource{Client: rc}).Market(context.Background()); ok {
		t.Fatal("market state outlived the rate service")
	}
}
