package tenancy

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
)

func TestNormalizeHost(t *testing.T) {
	cases := map[string]string{
		"Shop.Example.COM":      "shop.example.com",
		"shop.example.com:8080": "shop.example.com",
		"shop.example.com.":     "shop.example.com",
		"  shop.example.com ":   "shop.example.com",
		"[::1]:8080":            "::1",
		"":                      "",
	}
	for in, want := range cases {
		if got := NormalizeHost(in); got != want {
			t.Errorf("NormalizeHost(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCheckStatusRules(t *testing.T) {
	cases := []struct {
		status Status
		method string
		want   error
	}{
		{StatusActive, "POST", nil},
		{StatusActive, "GET", nil},
		{StatusLapsed, "GET", nil},
		{StatusLapsed, "HEAD", nil},
		{StatusLapsed, "POST", ErrLapsed},
		{StatusLapsed, "DELETE", ErrLapsed},
		{StatusSuspended, "GET", ErrSuspended},
		{StatusSuspended, "POST", ErrSuspended},
		{Status("weird"), "GET", ErrSuspended},
	}
	for _, c := range cases {
		if got := (Tenant{Status: c.status}).Check(c.method); !errors.Is(got, c.want) {
			t.Errorf("%s %s: got %v want %v", c.status, c.method, got, c.want)
		}
	}
}

func TestTenantJSONHidesInternalID(t *testing.T) {
	b, err := json.Marshal(Tenant{ID: 99, UUID: "u", Name: "n", Status: StatusActive})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "99") || strings.Contains(string(b), `"id"`) {
		t.Fatalf("internal id leaked: %s", b)
	}
}

func TestContextRoundTrip(t *testing.T) {
	if _, ok := FromContext(context.Background()); ok {
		t.Fatal("empty context has no tenant")
	}
	got, ok := FromContext(NewContext(context.Background(), Tenant{ID: 3, Name: "x"}))
	if !ok || got.ID != 3 {
		t.Fatalf("got %+v %v", got, ok)
	}
}

type fakeStore struct {
	calls atomic.Int32
	byDom map[string]Tenant
	err   error
}

func (f *fakeStore) ByDomain(_ context.Context, d string) (Tenant, error) {
	f.calls.Add(1)
	if f.err != nil {
		return Tenant{}, f.err
	}
	t, ok := f.byDom[d]
	if !ok {
		return Tenant{}, ErrNotFound
	}
	return t, nil
}

func newRedis(t *testing.T) (*miniredis.Miniredis, RedisCache) {
	t.Helper()
	mr := miniredis.RunT(t)
	c := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = c.Close() })
	return mr, RedisCache{Client: c}
}

func TestResolverCachesHit(t *testing.T) {
	mr, cache := newRedis(t)
	st := &fakeStore{byDom: map[string]Tenant{"a.test": {ID: 5, UUID: "u5", Name: "A", Status: StatusActive}}}
	r := &Resolver{Store: st, Cache: cache, TTL: time.Minute}
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		got, err := r.Resolve(ctx, "A.test:443")
		if err != nil || got.ID != 5 || got.UUID != "u5" {
			t.Fatalf("got %+v %v", got, err)
		}
	}
	if n := st.calls.Load(); n != 1 {
		t.Fatalf("store called %d times, want 1", n)
	}
	if ttl := mr.TTL(keyPrefix + "a.test"); ttl <= 0 || ttl > time.Minute {
		t.Fatalf("ttl = %v", ttl)
	}
}

func TestResolverNegativeCache(t *testing.T) {
	_, cache := newRedis(t)
	st := &fakeStore{byDom: map[string]Tenant{}}
	r := &Resolver{Store: st, Cache: cache, TTL: time.Minute}
	for i := 0; i < 3; i++ {
		if _, err := r.Resolve(context.Background(), "nope.test"); !errors.Is(err, ErrNotFound) {
			t.Fatalf("got %v", err)
		}
	}
	if n := st.calls.Load(); n != 1 {
		t.Fatalf("store called %d times, want 1", n)
	}
}

func TestResolverInvalidate(t *testing.T) {
	_, cache := newRedis(t)
	st := &fakeStore{byDom: map[string]Tenant{"a.test": {ID: 1, Status: StatusActive}}}
	r := &Resolver{Store: st, Cache: cache, TTL: time.Minute}
	ctx := context.Background()
	_, _ = r.Resolve(ctx, "a.test")
	if err := r.Invalidate(ctx, "A.test"); err != nil {
		t.Fatal(err)
	}
	_, _ = r.Resolve(ctx, "a.test")
	if n := st.calls.Load(); n != 2 {
		t.Fatalf("store called %d times, want 2", n)
	}
}

func TestResolverFallsBackWhenCacheDown(t *testing.T) {
	mr, cache := newRedis(t)
	mr.Close() // every cache call now fails
	st := &fakeStore{byDom: map[string]Tenant{"a.test": {ID: 1, Status: StatusActive}}}
	r := &Resolver{Store: st, Cache: cache, TTL: time.Minute}
	got, err := r.Resolve(context.Background(), "a.test")
	if err != nil || got.ID != 1 {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestResolverIgnoresCorruptCacheEntry(t *testing.T) {
	mr, cache := newRedis(t)
	_ = mr.Set(keyPrefix+"a.test", "{not json")
	st := &fakeStore{byDom: map[string]Tenant{"a.test": {ID: 1, Status: StatusActive}}}
	r := &Resolver{Store: st, Cache: cache, TTL: time.Minute}
	got, err := r.Resolve(context.Background(), "a.test")
	if err != nil || got.ID != 1 {
		t.Fatalf("got %+v %v", got, err)
	}
}

func TestResolverWithoutCacheAndErrors(t *testing.T) {
	st := &fakeStore{byDom: map[string]Tenant{"a.test": {ID: 1, Status: StatusActive}}}
	r := &Resolver{Store: st}
	if _, err := r.Resolve(context.Background(), ""); !errors.Is(err, ErrNotFound) {
		t.Fatalf("empty host: %v", err)
	}
	if _, err := r.Resolve(context.Background(), "a.test"); err != nil {
		t.Fatal(err)
	}
	if err := r.Invalidate(context.Background(), "a.test"); err != nil {
		t.Fatal(err)
	}
	boom := errors.New("db down")
	r2 := &Resolver{Store: &fakeStore{err: boom}}
	if _, err := r2.Resolve(context.Background(), "a.test"); !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
}

func TestResolverDefaultsTTLWhenUnset(t *testing.T) {
	for _, ttl := range []time.Duration{0, -time.Second} {
		mr, cache := newRedis(t)
		st := &fakeStore{byDom: map[string]Tenant{"a.test": {ID: 1, Status: StatusActive}}}
		r := &Resolver{Store: st, Cache: cache, TTL: ttl}
		if _, err := r.Resolve(context.Background(), "a.test"); err != nil {
			t.Fatal(err)
		}
		if got := mr.TTL(keyPrefix + "a.test"); got <= 0 || got > DefaultTTL {
			t.Fatalf("ttl %v: stored with expiry %v, want 0 < x <= %v", ttl, got, DefaultTTL)
		}
	}
}
