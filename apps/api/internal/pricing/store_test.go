package pricing_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

type pgFixture struct {
	d          *testutil.DB
	a, b       testutil.Tenant
	custA      int64
	custAUUID  string
	custA2UUID string
	custBUUID  string
	svc        *pricing.Service
	rates      *rates
}

func newPG(t *testing.T) *pgFixture {
	t.Helper()
	d := testutil.NewDB(t)
	f := &pgFixture{d: d}
	f.a = d.SeedTenant(t, "Shop A", "a.example.test", "active")
	f.b = d.SeedTenant(t, "Shop B", "b.example.test", "active")
	f.custA = d.SeedCustomer(t, f.a.ID, "+911111111111")
	custA2 := d.SeedCustomer(t, f.a.ID, "+912222222222")
	custB := d.SeedCustomer(t, f.b.ID, "+911111111111") // same phone, other tenant
	uuidOf := func(id int64) string {
		var u string
		if err := d.Admin.QueryRow(context.Background(), "SELECT uuid::text FROM customers WHERE id=$1", id).Scan(&u); err != nil {
			t.Fatal(err)
		}
		return u
	}
	f.custAUUID, f.custA2UUID, f.custBUUID = uuidOf(f.custA), uuidOf(custA2), uuidOf(custB)
	if _, err := d.Admin.Exec(context.Background(), "UPDATE customers SET kyc_tier='full', kyc_provider='seed', kyc_verified_at=now() WHERE id=$1", custA2); err != nil {
		t.Fatal(err)
	}
	f.rates = &rates{open: true}
	f.svc = &pricing.Service{Store: pricing.PGStore{Pool: d.App}, Rates: f.rates}
	return f
}

func (f *pgFixture) setting(t *testing.T, tenantID int64, sql string, args ...any) {
	t.Helper()
	if _, err := f.d.Admin.Exec(context.Background(), sql, append([]any{tenantID}, args...)...); err != nil {
		t.Fatalf("seed settings: %v", err)
	}
}

func ctxFor(t testutil.Tenant) context.Context { return db.WithTenantID(context.Background(), t.ID) }

func TestPGSettingsAreTenantScoped(t *testing.T) {
	f := newPG(t)
	f.setting(t, f.a.ID, `INSERT INTO pricing_settings (tenant_id, metal, margin_type, margin_value, gst_enabled, gst_bps, min_purchase_paise)
		VALUES ($1, 'gold', 'percent', 200, true, 300, 10000)`)
	f.setting(t, f.b.ID, `INSERT INTO pricing_settings (tenant_id, metal, price_mode, fixed_rate_paise_g) VALUES ($1, 'gold', 'fixed', 7400000)`)
	store := pricing.PGStore{Pool: f.d.App}

	a, err := store.Settings(ctxFor(f.a), pricing.Gold)
	if err != nil {
		t.Fatal(err)
	}
	want := pricing.Settings{Metal: pricing.Gold, Mode: pricing.Dynamic, MarginType: pricing.MarginPercent, MarginValue: 200, GSTEnabled: true,
		GSTBps: 300, MinPurchasePaise: 10_000, MaxTxnNoKYCPaise: 5_000_000, MaxTxnFullKYCPaise: 20_000_000}
	if a != want {
		t.Fatalf("tenant A settings:\n got %+v\nwant %+v", a, want)
	}
	b, err := store.Settings(ctxFor(f.b), pricing.Gold)
	if err != nil || b.Mode != pricing.Fixed || b.FixedRatePaiseG != 7_400_000 {
		t.Fatalf("tenant B settings %+v %v", b, err)
	}
	if _, err := store.Settings(ctxFor(f.a), pricing.Silver); !errors.Is(err, pricing.ErrNoSettings) {
		t.Fatalf("missing metal: %v", err)
	}
	all, err := store.AllSettings(ctxFor(f.a))
	if err != nil || len(all) != 1 || all[0].Metal != pricing.Gold {
		t.Fatalf("all settings %+v %v", all, err)
	}
	if _, err := store.Settings(context.Background(), pricing.Gold); !errors.Is(err, db.ErrNoTenant) {
		t.Fatalf("no tenant must fail closed, got %v", err)
	}
}

func TestPGQuoteRoundTripAndIsolation(t *testing.T) {
	f := newPG(t)
	f.setting(t, f.a.ID, `INSERT INTO pricing_settings (tenant_id, metal, margin_type, margin_value, gst_enabled, gst_bps)
		VALUES ($1, 'gold', 'fixed_amount', 50000, true, 300)`)
	f.setting(t, f.b.ID, `INSERT INTO pricing_settings (tenant_id, metal) VALUES ($1, 'gold')`)
	f.rates.age = 0
	ctx := ctxFor(f.a)

	q, err := f.svc.CreateQuote(ctx, pricing.QuoteRequest{CustomerUUID: f.custAUUID, Metal: pricing.Gold, AmountPaise: 1_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if len(q.UUID) != 36 || q.Breakdown.FinalRatePaiseG != 7_776_500 || q.QuantityMg != 128 {
		t.Fatalf("%+v", q)
	}
	got, err := f.svc.GetQuote(ctx, f.custAUUID, q.UUID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Breakdown != q.Breakdown || got.AmountPaise != q.AmountPaise || got.QuantityMg != q.QuantityMg ||
		got.GSTBps != 300 || got.MarginType != pricing.MarginFixedAmount || got.MarginValue != 50_000 ||
		got.Metal != pricing.Gold || got.CustomerUUID != f.custAUUID {
		t.Fatalf("round trip:\n got %+v\nwant %+v", got, q)
	}
	if d := got.ExpiresAt.Sub(got.CreatedAt); d < pricing.MinQuoteTTL || d > pricing.MaxQuoteTTL {
		t.Fatalf("lock %v", d)
	}
	// Another customer of the same tenant cannot read it.
	if _, err := f.svc.GetQuote(ctx, f.custA2UUID, q.UUID); !errors.Is(err, pricing.ErrQuoteNotFound) {
		t.Fatalf("same tenant, other customer: %v", err)
	}
	// Another tenant cannot read it, even with a valid customer of its own.
	if _, err := f.svc.GetQuote(ctxFor(f.b), f.custBUUID, q.UUID); !errors.Is(err, pricing.ErrQuoteNotFound) {
		t.Fatalf("other tenant: %v", err)
	}
	// Another tenant cannot even see the customer.
	if _, err := f.svc.GetQuote(ctxFor(f.b), f.custAUUID, q.UUID); !errors.Is(err, pricing.ErrCustomerNotFound) {
		t.Fatalf("other tenant's customer: %v", err)
	}
	// Quoting for a customer of another tenant fails closed.
	if _, err := f.svc.CreateQuote(ctxFor(f.b), pricing.QuoteRequest{CustomerUUID: f.custAUUID, Metal: pricing.Gold, AmountPaise: 100_000}); !errors.Is(err, pricing.ErrCustomerNotFound) {
		t.Fatalf("cross tenant quote: %v", err)
	}
	var n int
	if err := f.d.Admin.QueryRow(context.Background(), "SELECT count(*) FROM rate_quotes").Scan(&n); err != nil || n != 1 {
		t.Fatalf("quotes stored: %d %v", n, err)
	}
}

func TestPGKYCTierDrivesTheLimit(t *testing.T) {
	f := newPG(t)
	f.setting(t, f.a.ID, `INSERT INTO pricing_settings (tenant_id, metal, min_purchase_paise) VALUES ($1, 'gold', 10000)`)
	ctx := ctxFor(f.a)
	req := func(c string, amt int64) error {
		_, err := f.svc.CreateQuote(ctx, pricing.QuoteRequest{CustomerUUID: c, Metal: pricing.Gold, AmountPaise: amt})
		return err
	}
	if err := req(f.custAUUID, 5_000_001); !errors.Is(err, pricing.ErrKYCRequired) {
		t.Fatalf("no kyc: %v", err)
	}
	if err := req(f.custA2UUID, 5_000_001); err != nil {
		t.Fatalf("full kyc: %v", err)
	}
	if err := req(f.custA2UUID, 20_000_001); !errors.Is(err, pricing.ErrOverLimit) {
		t.Fatalf("over: %v", err)
	}
	if err := req(f.custAUUID, 9_999); !errors.Is(err, pricing.ErrBelowMinimum) {
		t.Fatalf("minimum: %v", err)
	}
}

func TestPGMigrationConstraints(t *testing.T) {
	f := newPG(t)
	ctx := context.Background()
	bad := []struct{ name, sql string }{
		{"negative margin", `INSERT INTO pricing_settings (tenant_id, metal, margin_value) VALUES ($1, 'gold', -1)`},
		{"gst above 100 percent", `INSERT INTO pricing_settings (tenant_id, metal, gst_bps) VALUES ($1, 'gold', 10001)`},
		{"percent margin above cap", `INSERT INTO pricing_settings (tenant_id, metal, margin_type, margin_value) VALUES ($1, 'gold', 'percent', 100001)`},
		{"negative kyc limit", `INSERT INTO pricing_settings (tenant_id, metal, max_txn_paise_no_kyc) VALUES ($1, 'gold', -1)`},
		{"zero fixed rate", `INSERT INTO pricing_settings (tenant_id, metal, price_mode, fixed_rate_paise_g) VALUES ($1, 'gold', 'fixed', 0)`},
		{"fixed without rate", `INSERT INTO pricing_settings (tenant_id, metal, price_mode) VALUES ($1, 'gold', 'fixed')`},
	}
	for _, c := range bad {
		t.Run(c.name, func(t *testing.T) {
			if _, err := f.d.Admin.Exec(ctx, c.sql, f.a.ID); err == nil {
				t.Fatal("accepted")
			}
		})
	}

	insert := func(created, expires time.Time, final, base, margin, gst int64) error {
		_, err := f.d.Admin.Exec(ctx, `INSERT INTO rate_quotes (tenant_id, customer_id, metal, price_mode, base_rate_paise_g, margin_paise_g,
			gst_paise_g, final_rate_paise_g, amount_paise, quantity_mg, created_at, expires_at)
			VALUES ($1, $2, 'gold', 'dynamic', $3, $4, $5, $6, 1000, 1, $7, $8)`,
			f.a.ID, f.custA, base, margin, gst, final, created, expires)
		return err
	}
	now := time.Now().UTC()
	cases := []struct {
		name    string
		created time.Time
		expires time.Time
		final   int64
		ok      bool
	}{
		{"two minutes", now, now.Add(2 * time.Minute), 1_100, true},
		{"three minutes", now, now.Add(3 * time.Minute), 1_100, true},
		{"one minute lock refused", now, now.Add(time.Minute), 1_100, false},
		{"four minute lock refused", now, now.Add(4 * time.Minute), 1_100, false},
		{"parts must add up", now, now.Add(150 * time.Second), 1_099, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := insert(c.created, c.expires, c.final, 1_000, 60, 40)
			if (err == nil) != c.ok {
				t.Fatalf("ok=%v err=%v", c.ok, err)
			}
		})
	}
	if _, err := f.d.Admin.Exec(ctx, `INSERT INTO rate_quotes (tenant_id, customer_id, metal, price_mode, base_rate_paise_g, margin_paise_g,
		gst_paise_g, final_rate_paise_g, amount_paise, quantity_mg, expires_at)
		VALUES ($1, $2, 'gold', 'dynamic', 1000, 0, 0, 1000, 0, 1, now() + interval '150 seconds')`, f.a.ID, f.custA); err == nil {
		t.Fatal("zero amount quote accepted")
	}
}

// The queries compare the uuid column natively, so a malformed id is answered before it reaches the database.
func TestPGMalformedUUIDIsNotFoundNotAnError(t *testing.T) {
	f := newPG(t)
	f.setting(t, f.a.ID, `INSERT INTO pricing_settings (tenant_id, metal) VALUES ($1, 'gold')`)
	ctx := ctxFor(f.a)
	for _, bad := range []string{"", "nope", "1' OR '1'='1", "123"} {
		if _, err := f.svc.GetQuote(ctx, bad, bad); !errors.Is(err, pricing.ErrCustomerNotFound) {
			t.Fatalf("customer %q: %v", bad, err)
		}
		if _, err := f.svc.GetQuote(ctx, f.custAUUID, bad); !errors.Is(err, pricing.ErrQuoteNotFound) {
			t.Fatalf("quote %q: %v", bad, err)
		}
	}
	// A well formed uuid in upper case still resolves.
	q, err := f.svc.CreateQuote(ctx, pricing.QuoteRequest{CustomerUUID: f.custAUUID, Metal: pricing.Gold, AmountPaise: 1_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.GetQuote(ctx, strings.ToUpper(f.custAUUID), strings.ToUpper(q.UUID)); err != nil {
		t.Fatalf("upper case uuid: %v", err)
	}
}
