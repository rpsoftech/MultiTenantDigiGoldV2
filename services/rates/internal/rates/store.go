package rates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Store is the shared cache of the latest rates.
type Store interface {
	Latest(ctx context.Context, m Metal) (Rate, bool, error)
	Save(ctx context.Context, r Rate) error
	// SaveIfNewer stores r unless a rate with a later as_of is already there, in one atomic step.
	// It reports whether r was stored.
	SaveIfNewer(ctx context.Context, r Rate) (bool, error)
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

// saveIfNewer compares and sets in one script, so two concurrent ingests of the same metal cannot let the older
// rate win. KEYS[1] is the rate, KEYS[2] the as_of of the stored rate in unix microseconds.
var saveIfNewer = redis.NewScript(`
local cur = redis.call('GET', KEYS[2])
if cur and tonumber(cur) > tonumber(ARGV[2]) then
  return 0
end
redis.call('SET', KEYS[1], ARGV[1])
redis.call('SET', KEYS[2], ARGV[2])
return 1`)

// SaveIfNewer implements Store. An equal as_of is stored again so a retry is idempotent.
func (s RedisStore) SaveIfNewer(ctx context.Context, r Rate) (bool, error) {
	b, err := json.Marshal(r)
	if err != nil {
		return false, err
	}
	// Microseconds: a Redis script reads numbers as doubles, which keep integers exact only up to 2^53.
	asOf := strconv.FormatInt(r.AsOf.UnixMicro(), 10)
	n, err := saveIfNewer.Run(ctx, s.Client, []string{KeyRatePrefix + string(r.Metal), KeyAsOfPrefix + string(r.Metal)}, b, asOf).Int()
	if err != nil {
		return false, fmt.Errorf("rates: save %s: %w", r.Metal, err)
	}
	return n == 1, nil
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
