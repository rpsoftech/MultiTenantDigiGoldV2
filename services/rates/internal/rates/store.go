package rates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// Store is the shared cache of the latest rates.
type Store interface {
	Latest(ctx context.Context, m Metal) (Rate, bool, error)
	Save(ctx context.Context, r Rate) error
	SaveMarket(ctx context.Context, m Market) error
	Holidays(ctx context.Context) (map[string]bool, error)
}

// RedisStore keeps rates and market state in Redis.
type RedisStore struct {
	Client redis.Cmdable
	// MarketTTL bounds how long market state is trusted if the service dies. Default 90s.
	MarketTTL time.Duration
}

// Latest returns the cached rate for a metal.
func (s RedisStore) Latest(ctx context.Context, m Metal) (Rate, bool, error) {
	b, err := s.Client.Get(ctx, KeyRatePrefix+string(m)).Bytes()
	if errors.Is(err, redis.Nil) {
		return Rate{}, false, nil
	}
	if err != nil {
		return Rate{}, false, fmt.Errorf("rates: get %s: %w", m, err)
	}
	var r Rate
	if err := json.Unmarshal(b, &r); err != nil {
		return Rate{}, false, fmt.Errorf("rates: decode %s: %w", m, err)
	}
	return r, true, nil
}

// Save stores the rate. Rates have no expiry: the API judges staleness from as_of.
func (s RedisStore) Save(ctx context.Context, r Rate) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if err := s.Client.Set(ctx, KeyRatePrefix+string(r.Metal), b, 0).Err(); err != nil {
		return fmt.Errorf("rates: save %s: %w", r.Metal, err)
	}
	return nil
}

// SaveMarket stores the market state with a short expiry.
func (s RedisStore) SaveMarket(ctx context.Context, m Market) error {
	ttl := s.MarketTTL
	if ttl <= 0 {
		ttl = 90 * time.Second
	}
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return s.Client.Set(ctx, KeyMarket, b, ttl).Err()
}

// Holidays returns the runtime holiday set.
func (s RedisStore) Holidays(ctx context.Context) (map[string]bool, error) {
	members, err := s.Client.SMembers(ctx, KeyHolidays).Result()
	if err != nil {
		return nil, fmt.Errorf("rates: holidays: %w", err)
	}
	out := make(map[string]bool, len(members))
	for _, d := range members {
		out[d] = true
	}
	return out, nil
}
