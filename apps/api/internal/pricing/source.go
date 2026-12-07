package pricing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// Redis keys written by services/rates. Keep in step with that service.
const (
	keyRatePrefix = "rates:latest:"
	keyMarket     = "rates:market"
)

// VendorRate is the latest vendor rate for a metal, paise per gram.
type VendorRate struct {
	RatePaiseG int64
	AsOf       time.Time
}

// MarketState is whether trading is open. The rate service refreshes it constantly and lets it expire if it stops.
type MarketState struct {
	Open   bool
	Reason string
}

// RateSource reads the shared rate cache. ok is false when nothing is cached.
type RateSource interface {
	Vendor(ctx context.Context, m Metal) (r VendorRate, ok bool, err error)
	Market(ctx context.Context) (s MarketState, ok bool, err error)
}

// RedisSource reads the cache the rate service fills.
type RedisSource struct{ Client redis.Cmdable }

type rateJSON struct {
	RatePaiseG int64     `json:"rate_paise_g"`
	AsOf       time.Time `json:"as_of"`
}

type marketJSON struct {
	Open   bool   `json:"open"`
	Reason string `json:"reason"`
}

// Vendor implements RateSource.
func (s RedisSource) Vendor(ctx context.Context, m Metal) (VendorRate, bool, error) {
	b, err := s.Client.Get(ctx, keyRatePrefix+string(m)).Bytes()
	if errors.Is(err, redis.Nil) {
		return VendorRate{}, false, nil
	}
	if err != nil {
		return VendorRate{}, false, fmt.Errorf("pricing: read rate: %w", err)
	}
	var j rateJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return VendorRate{}, false, fmt.Errorf("pricing: decode rate: %w", err)
	}
	return VendorRate{RatePaiseG: j.RatePaiseG, AsOf: j.AsOf}, true, nil
}

// Market implements RateSource.
func (s RedisSource) Market(ctx context.Context) (MarketState, bool, error) {
	b, err := s.Client.Get(ctx, keyMarket).Bytes()
	if errors.Is(err, redis.Nil) {
		return MarketState{}, false, nil
	}
	if err != nil {
		return MarketState{}, false, fmt.Errorf("pricing: read market: %w", err)
	}
	var j marketJSON
	if err := json.Unmarshal(b, &j); err != nil {
		return MarketState{}, false, fmt.Errorf("pricing: decode market: %w", err)
	}
	return MarketState{Open: j.Open, Reason: j.Reason}, true, nil
}
