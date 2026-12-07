package rates

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Tenant is what the rate service needs to know about a tenant.
type Tenant struct {
	UUID   string
	Status string // active, suspended or lapsed
}

// Errors from tenant resolution.
var (
	ErrUnknownTenant   = errors.New("rates: unknown tenant")
	ErrTenantSuspended = errors.New("rates: tenant suspended")
)

// TenantResolver finds a tenant by its public uuid (mobile app) or by its domain (web).
type TenantResolver interface {
	ByUUID(ctx context.Context, uuid string) (Tenant, error)
	ByDomain(ctx context.Context, domain string) (Tenant, error)
}

// DisplayPrice is the per-gram price a tenant shows its customers. Display only: the API recomputes every quote.
type DisplayPrice struct {
	Mode       string `json:"mode"` // dynamic or fixed
	RatePaiseG int64  `json:"rate_paise_g"`
}

// Pricer turns a vendor rate into the tenant's display price.
type Pricer interface {
	Display(ctx context.Context, tenantUUID string, m Metal, base int64) (DisplayPrice, bool)
}

// PGDirectory resolves tenants and loads pricing settings from Postgres.
// It reads tenants, tenant_domains and pricing_settings only. It needs a login that can read across tenants,
// because it serves rooms for many tenants at once. It never writes.
type PGDirectory struct {
	Pool *pgxpool.Pool
	TTL  time.Duration // pricing settings cache, default 30s

	mu    sync.Mutex
	cache map[string]cachedSettings
	now   func() time.Time
}

type settings struct {
	Mode       string
	FixedRate  int64
	MarginType string
	MarginVal  int64
	GST        bool
	GSTBps     int64
}

type cachedSettings struct {
	s       map[Metal]settings
	expires time.Time
}

// ByUUID implements TenantResolver.
func (d *PGDirectory) ByUUID(ctx context.Context, uuid string) (Tenant, error) {
	return d.one(ctx, `SELECT uuid::text, status::text FROM tenants WHERE uuid::text = $1`, uuid)
}

// ByDomain implements TenantResolver.
func (d *PGDirectory) ByDomain(ctx context.Context, domain string) (Tenant, error) {
	return d.one(ctx, `SELECT t.uuid::text, t.status::text FROM tenants t
		JOIN tenant_domains d ON d.tenant_id = t.id WHERE d.domain = $1`, domain)
}

func (d *PGDirectory) one(ctx context.Context, q, arg string) (Tenant, error) {
	var t Tenant
	err := d.Pool.QueryRow(ctx, q, arg).Scan(&t.UUID, &t.Status)
	if errors.Is(err, pgx.ErrNoRows) {
		return Tenant{}, ErrUnknownTenant
	}
	if err != nil {
		return Tenant{}, fmt.Errorf("rates: tenant lookup: %w", err)
	}
	return t, nil
}

func (d *PGDirectory) load(ctx context.Context, tenantUUID string) (map[Metal]settings, error) {
	rows, err := d.Pool.Query(ctx, `SELECT p.metal::text, p.price_mode::text, COALESCE(p.fixed_rate_paise_g, 0),
			p.margin_type::text, p.margin_value, p.gst_enabled, p.gst_bps
		FROM pricing_settings p JOIN tenants t ON t.id = p.tenant_id WHERE t.uuid::text = $1`, tenantUUID)
	if err != nil {
		return nil, fmt.Errorf("rates: pricing settings: %w", err)
	}
	defer rows.Close()
	out := map[Metal]settings{}
	for rows.Next() {
		var m string
		var s settings
		if err := rows.Scan(&m, &s.Mode, &s.FixedRate, &s.MarginType, &s.MarginVal, &s.GST, &s.GSTBps); err != nil {
			return nil, err
		}
		out[Metal(m)] = s
	}
	return out, rows.Err()
}

// Display implements Pricer.
func (d *PGDirectory) Display(ctx context.Context, tenantUUID string, m Metal, base int64) (DisplayPrice, bool) {
	now := time.Now
	if d.now != nil {
		now = d.now
	}
	ttl := d.TTL
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	d.mu.Lock()
	if d.cache == nil {
		d.cache = map[string]cachedSettings{}
	}
	c, ok := d.cache[tenantUUID]
	d.mu.Unlock()
	if !ok || now().After(c.expires) {
		s, err := d.load(ctx, tenantUUID)
		if err != nil {
			if !ok {
				return DisplayPrice{}, false
			}
			s = c.s // keep serving the last settings if the database blips
		}
		c = cachedSettings{s: s, expires: now().Add(ttl)}
		d.mu.Lock()
		d.cache[tenantUUID] = c
		d.mu.Unlock()
	}
	s, ok := c.s[m]
	if !ok {
		return DisplayPrice{}, false
	}
	return computeDisplay(s, base), true
}

// computeDisplay mirrors the API pricing formula: base plus margin, then GST on the sum, each step rounded
// half up to a whole paisa. Fixed mode uses the tenant's rate with no margin.
func computeDisplay(s settings, base int64) DisplayPrice {
	margin := int64(0)
	if s.Mode == "fixed" {
		// The tenant's own price: the vendor rate and the margin do not apply.
		base = s.FixedRate
	} else {
		switch s.MarginType {
		case "fixed_amount":
			margin = s.MarginVal
		case "percent":
			margin = (base*s.MarginVal + 5000) / 10000
		}
	}
	sub := base + margin
	gst := int64(0)
	if s.GST {
		gst = (sub*s.GSTBps + 5000) / 10000
	}
	mode := "dynamic"
	if s.Mode == "fixed" {
		mode = "fixed"
	}
	return DisplayPrice{Mode: mode, RatePaiseG: sub + gst}
}
