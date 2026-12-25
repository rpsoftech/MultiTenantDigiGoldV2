package server_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
)

// tenantStore records the tenant id each call ran under, to prove the middleware scoped the request.
type tenantStore struct{ seen *[]int64 }

func (s tenantStore) note(ctx context.Context) {
	id, _ := db.TenantID(ctx)
	*s.seen = append(*s.seen, id)
}

func (s tenantStore) Settings(ctx context.Context, m pricing.Metal) (pricing.Settings, error) {
	s.note(ctx)
	return pricing.Settings{Metal: m, Mode: pricing.Fixed, FixedRatePaiseG: 9_000, MarginType: pricing.MarginNone}, nil
}

func (s tenantStore) AllSettings(ctx context.Context) ([]pricing.Settings, error) {
	s.note(ctx)
	return []pricing.Settings{{Metal: pricing.Silver, Mode: pricing.Fixed, FixedRatePaiseG: 9_000, MarginType: pricing.MarginNone}}, nil
}

func (s tenantStore) Customer(ctx context.Context, _ string) (pricing.Customer, error) {
	s.note(ctx)
	return pricing.Customer{ID: 1, UUID: "c", KYC: pricing.KYCFull}, nil
}

func (s tenantStore) SaveQuote(ctx context.Context, _ int64, _ pricing.Quote) (string, error) {
	s.note(ctx)
	return "q", nil
}

func (s tenantStore) Quote(context.Context, int64, string) (pricing.Quote, error) {
	return pricing.Quote{}, pricing.ErrQuoteNotFound
}

type noRates struct{}

func (noRates) Vendor(context.Context, pricing.Metal) (pricing.VendorRate, bool, error) {
	return pricing.VendorRate{}, false, nil
}
func (noRates) Market(context.Context) (pricing.MarketState, bool, error) {
	return pricing.MarketState{}, false, nil
}

func pricingApp(seen *[]int64, withPricing, withCustomer bool) *fiber.App {
	store := memStore{
		"active.test":    {ID: 7, UUID: "11111111-1111-1111-1111-111111111111", Name: "Active", Status: tenancy.StatusActive},
		"suspended.test": {ID: 2, UUID: "22222222-2222-2222-2222-222222222222", Name: "Susp", Status: tenancy.StatusSuspended},
		"lapsed.test":    {ID: 3, UUID: "33333333-3333-3333-3333-333333333333", Name: "Lapsed", Status: tenancy.StatusLapsed},
	}
	d := server.Deps{Logger: quiet, DB: pinger{}, Resolver: &tenancy.Resolver{Store: store}}
	if withPricing {
		d.Pricing = &pricing.Service{Store: tenantStore{seen}, Rates: noRates{}, Now: func() time.Time { return time.Now() }}
	}
	if withCustomer {
		d.Customer = func(fiber.Ctx) (string, bool) { return "c", true }
	}
	return mustNew(nil, d)
}

func TestPricingRatesRunUnderTheRequestTenant(t *testing.T) {
	var seen []int64
	code, body := do(t, pricingApp(&seen, true, false), "GET", "active.test", "/v1/rates")
	if code != 200 || !strings.Contains(body, `"final_rate_paise_g":9000`) {
		t.Fatalf("%d %s", code, body)
	}
	if len(seen) != 1 || seen[0] != 7 {
		t.Fatalf("store ran under tenants %v, want [7]", seen)
	}
}

func TestPricingRoutesFollowTenantStatus(t *testing.T) {
	var seen []int64
	app := pricingApp(&seen, true, true)
	if code, _ := do(t, app, "GET", "unknown.test", "/v1/rates"); code != 404 {
		t.Fatalf("unknown domain: %d", code)
	}
	if code, _ := do(t, app, "GET", "suspended.test", "/v1/rates"); code != 403 {
		t.Fatalf("suspended: %d", code)
	}
	if code, _ := do(t, app, "GET", "lapsed.test", "/v1/rates"); code != 200 {
		t.Fatalf("lapsed may read prices: %d", code)
	}
	req := httptest.NewRequest("POST", "/v1/quotes", strings.NewReader(`{"metal":"silver","amount_paise":9000}`))
	req.Host = "lapsed.test"
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 403 {
		t.Fatalf("lapsed tenant must not take new quotes: %d", resp.StatusCode)
	}
	for _, id := range seen {
		if id == 2 {
			t.Fatal("suspended tenant reached the pricing store")
		}
	}
}

func TestPricingNotMountedWhenNotConfigured(t *testing.T) {
	var seen []int64
	if code, _ := do(t, pricingApp(&seen, false, false), "GET", "active.test", "/v1/rates"); code != 404 {
		t.Fatalf("got %d", code)
	}
	// Prices exist but no sign in is wired: quotes stay off.
	app := pricingApp(&seen, true, false)
	req := httptest.NewRequest("POST", "/v1/quotes", strings.NewReader(`{}`))
	req.Host = "active.test"
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 404 && resp.StatusCode != 405 {
		t.Fatalf("quotes mounted without sign in: %d", resp.StatusCode)
	}
}

func TestPricingQuoteCreatedUnderTenant(t *testing.T) {
	var seen []int64
	app := pricingApp(&seen, true, true)
	req := httptest.NewRequest("POST", "/v1/quotes", strings.NewReader(`{"metal":"silver","amount_paise":9000}`))
	req.Host = "active.test"
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 201 {
		t.Fatalf("%d", resp.StatusCode)
	}
	for _, id := range seen {
		if id != 7 {
			t.Fatalf("ran under tenant %d", id)
		}
	}
}
