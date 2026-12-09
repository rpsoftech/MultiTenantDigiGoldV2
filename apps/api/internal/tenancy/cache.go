package tenancy

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

// Cache stores resolved tenants by domain. Implementations must be safe for concurrent use.
type Cache interface {
	Get(ctx context.Context, key string) ([]byte, bool, error)
	Set(ctx context.Context, key string, val []byte, ttl time.Duration) error
	Del(ctx context.Context, key string) error
}

// RedisCache is a Cache backed by Redis.
type RedisCache struct{ Client redis.Cmdable }

func (c RedisCache) Get(ctx context.Context, key string) ([]byte, bool, error) {
	b, err := c.Client.Get(ctx, key).Bytes()
	if errors.Is(err, redis.Nil) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return b, true, nil
}

func (c RedisCache) Set(ctx context.Context, key string, val []byte, ttl time.Duration) error {
	return c.Client.Set(ctx, key, val, ttl).Err()
}

func (c RedisCache) Del(ctx context.Context, key string) error {
	return c.Client.Del(ctx, key).Err()
}

const (
	// DefaultTTL applies when a Resolver is built without a positive TTL, so entries always expire.
	DefaultTTL  = 60 * time.Second
	keyPrefix   = "tenant:domain:"
	missMarker  = "-"
	negativeTTL = 10 * time.Second
)

// Resolver turns a host name into a tenant. Redis sits in front of the database. A cache failure is logged and
// the database answers instead, so a Redis outage slows requests but never breaks them.
type Resolver struct {
	Store  Store
	Cache  Cache // may be nil
	TTL    time.Duration
	Logger *slog.Logger
}

// Resolve returns the tenant for host.
func (r *Resolver) Resolve(ctx context.Context, host string) (Tenant, error) {
	domain := NormalizeHost(host)
	if domain == "" {
		return Tenant{}, ErrNotFound
	}
	key := keyPrefix + domain

	if r.Cache != nil {
		b, ok, err := r.Cache.Get(ctx, key)
		switch {
		case err != nil:
			r.warn("tenant cache read failed", err)
		case ok && string(b) == missMarker:
			return Tenant{}, ErrNotFound
		case ok:
			var c cachedTenant
			if err := json.Unmarshal(b, &c); err == nil && c.ID > 0 {
				return Tenant(c), nil
			}
			r.warn("tenant cache entry unreadable", errors.New("bad json"))
		}
	}

	t, err := r.Store.ByDomain(ctx, domain)
	if errors.Is(err, ErrNotFound) {
		if r.Cache != nil {
			if cerr := r.Cache.Set(ctx, key, []byte(missMarker), negativeTTL); cerr != nil {
				r.warn("tenant cache write failed", cerr)
			}
		}
		return Tenant{}, err
	}
	if err != nil {
		return Tenant{}, err
	}
	if r.Cache != nil {
		if b, merr := json.Marshal(cachedTenant(t)); merr == nil {
			if cerr := r.Cache.Set(ctx, key, b, r.ttl()); cerr != nil {
				r.warn("tenant cache write failed", cerr)
			}
		}
	}
	return t, nil
}

// Invalidate drops the cached entry for host, for example after a status change.
func (r *Resolver) Invalidate(ctx context.Context, host string) error {
	if r.Cache == nil {
		return nil
	}
	return r.Cache.Del(ctx, keyPrefix+NormalizeHost(host))
}

func (r *Resolver) warn(msg string, err error) {
	if r.Logger != nil {
		r.Logger.Warn(msg, "error", err)
	}
}

// cachedTenant is the stored form. It keeps the internal id, which Tenant hides from JSON, because the cache is
// server side only. The field layout must match Tenant so the two convert directly.
type cachedTenant struct {
	ID          int64      `json:"id"`
	UUID        string     `json:"uuid"`
	Name        string     `json:"name"`
	Status      Status     `json:"status"`
	ExportUntil *time.Time `json:"export_until,omitempty"`
}

func (r *Resolver) ttl() time.Duration {
	if r.TTL > 0 {
		return r.TTL
	}
	return DefaultTTL
}
