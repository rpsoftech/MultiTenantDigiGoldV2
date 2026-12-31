package wiring

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
)

// goldSettings is a shop that sells gold at the vendor rate. Only the display prices are asked of it.
type goldSettings struct{ pricing.Store }

func (goldSettings) AllSettings(context.Context) ([]pricing.Settings, error) {
	return []pricing.Settings{{Metal: pricing.Gold, Mode: pricing.Dynamic, MarginType: pricing.MarginNone}}, nil
}

// RATE_MAX_AGE_SECONDS decides what both processes accept: the API's prices and the worker's SIP debits.
func TestRateMaxAgeSettingReachesEveryPrice(t *testing.T) {
	mr := miniredis.RunT(t)
	rc := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { rc.Close() })
	now := time.Date(2026, 12, 7, 6, 30, 0, 0, time.UTC)
	mr.Set("rates:market", `{"open":true,"reason":"open"}`)

	for _, seconds := range []int{10, 90} {
		cfg, err := config.LoadFrom(func(k string) (string, bool) {
			v, ok := map[string]string{"DATABASE_URL": "postgres://x@localhost/x", "SIP_PROVIDER": "fake",
				"RATE_MAX_AGE_SECONDS": fmt.Sprint(seconds)}[k]
			return v, ok
		})
		if err != nil {
			t.Fatal(err)
		}
		core := &Core{Cfg: cfg, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Pool: &db.Pool{}, Redis: rc}
		deps, err := core.APIDeps()
		if err != nil {
			t.Fatal(err)
		}
		plans, err := core.newSIP(notifyParts{})
		if err != nil {
			t.Fatal(err)
		}
		workerPrices, ok := plans.Prices.(*pricing.Service)
		if !ok {
			t.Fatalf("SIP quoter is a %T", plans.Prices)
		}
		for name, svc := range map[string]*pricing.Service{"api": deps.Pricing, "worker": workerPrices} {
			svc.Store, svc.Now = goldSettings{}, func() time.Time { return now }
			for age, want := range map[time.Duration]error{
				time.Duration(seconds-1) * time.Second: nil,
				time.Duration(seconds+1) * time.Second: pricing.ErrStaleRate,
			} {
				mr.Set("rates:latest:gold", fmt.Sprintf(`{"metal":"gold","rate_paise_g":720000,"as_of":%q}`,
					now.Add(-age).Format(time.RFC3339)))
				got, err := svc.Prices(context.Background())
				if err != nil || len(got) != 1 || !errors.Is(got[0].Err, want) {
					t.Errorf("%s, limit %ds, rate %s old: %+v %v, want %v", name, seconds, age, got, err, want)
				}
			}
		}
	}
}
