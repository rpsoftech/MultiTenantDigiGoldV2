package rates

import (
	"context"
	"sync"
)

type redisPing struct{ s RedisStore }

func (p redisPing) Ping(ctx context.Context) error { return p.s.Client.Ping(ctx).Err() }

// fakeTenants resolves tenants from maps.
type fakeTenants struct {
	byUUID   map[string]Tenant
	byDomain map[string]Tenant
}

func (f fakeTenants) ByUUID(_ context.Context, u string) (Tenant, error) {
	if t, ok := f.byUUID[u]; ok {
		return t, nil
	}
	return Tenant{}, ErrUnknownTenant
}

func (f fakeTenants) ByDomain(_ context.Context, d string) (Tenant, error) {
	if t, ok := f.byDomain[d]; ok {
		return t, nil
	}
	return Tenant{}, ErrUnknownTenant
}

// markupPricer shows each tenant a different price so tests can tell rooms apart.
type markupPricer struct {
	mu     sync.Mutex
	markup map[string]int64
}

func (p *markupPricer) Display(_ context.Context, tenant string, _ Metal, base int64) (DisplayPrice, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	m, ok := p.markup[tenant]
	if !ok {
		return DisplayPrice{}, false
	}
	return DisplayPrice{Mode: "dynamic", RatePaiseG: base + m}, true
}
