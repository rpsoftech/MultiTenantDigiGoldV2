package rates

import (
	"context"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// pgDirectory returns a directory backed by a throwaway migrated database. Skipped without TEST_DATABASE_URL,
// unless REQUIRE_TEST_DB is set.
func pgDirectory(t *testing.T) (*PGDirectory, *pgxpool.Pool) {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		if os.Getenv("REQUIRE_TEST_DB") != "" {
			t.Fatal("TEST_DATABASE_URL is not set")
		}
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	name := "r_" + strings.ReplaceAll(strings.ToLower(t.Name()), "/", "_") + "_" + time.Now().Format("150405")
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(base)
	u.Path = "/" + name
	pool, err := pgxpool.New(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		pool.Close()
		_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
		admin.Close()
	})
	_, file, _, _ := runtime.Caller(0)
	dir := filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "db", "migrations")
	files, _ := filepath.Glob(filepath.Join(dir, "*.sql"))
	sort.Strings(files)
	// The API runner owns this table; migration 0002 revokes access to it.
	if _, err := pool.Exec(ctx, "CREATE TABLE schema_migrations (version text PRIMARY KEY)"); err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pool.Exec(ctx, string(b)); err != nil {
			t.Fatalf("%s: %v", filepath.Base(f), err)
		}
	}
	return &PGDirectory{Pool: pool}, pool
}

func seedTenant(t *testing.T, pool *pgxpool.Pool, name, domain, status string) string {
	t.Helper()
	var id int64
	var uuid string
	ctx := context.Background()
	if err := pool.QueryRow(ctx, "INSERT INTO tenants (name, status) VALUES ($1, $2::tenant_status_t) RETURNING id, uuid::text", name, status).Scan(&id, &uuid); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "INSERT INTO tenant_domains (tenant_id, domain) VALUES ($1, $2)", id, domain); err != nil {
		t.Fatal(err)
	}
	return uuid
}

func tenantID(t *testing.T, pool *pgxpool.Pool, uuid string) int64 {
	t.Helper()
	var id int64
	if err := pool.QueryRow(context.Background(), "SELECT id FROM tenants WHERE uuid::text=$1", uuid).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestPGDirectoryResolvesTenants(t *testing.T) {
	d, pool := pgDirectory(t)
	ctx := context.Background()
	a := seedTenant(t, pool, "A", "a.example.test", "active")
	s := seedTenant(t, pool, "S", "s.example.test", "suspended")

	got, err := d.ByUUID(ctx, a)
	if err != nil || got.UUID != a || got.Status != "active" {
		t.Fatalf("by uuid %+v %v", got, err)
	}
	got, err = d.ByDomain(ctx, "s.example.test")
	if err != nil || got.UUID != s || got.Status != "suspended" {
		t.Fatalf("by domain %+v %v", got, err)
	}
	if _, err := d.ByDomain(ctx, "nope.example.test"); !errors.Is(err, ErrUnknownTenant) {
		t.Fatalf("unknown domain: %v", err)
	}
	if _, err := d.ByUUID(ctx, "00000000-0000-0000-0000-000000000000"); !errors.Is(err, ErrUnknownTenant) {
		t.Fatalf("unknown uuid: %v", err)
	}
	// Not a uuid at all must be a clean miss, not a database error.
	if _, err := d.ByUUID(ctx, "'; drop table tenants; --"); !errors.Is(err, ErrUnknownTenant) {
		t.Fatalf("garbage uuid: %v", err)
	}
}

func TestPGDirectoryDisplayPricesPerTenant(t *testing.T) {
	d, pool := pgDirectory(t)
	ctx := context.Background()
	a := seedTenant(t, pool, "A", "a.example.test", "active")
	b := seedTenant(t, pool, "B", "b.example.test", "active")
	c := seedTenant(t, pool, "C", "c.example.test", "active")
	mustExec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	mustExec(`INSERT INTO pricing_settings (tenant_id, metal, margin_type, margin_value, gst_enabled, gst_bps) VALUES ($1, 'gold', 'percent', 200, true, 300)`, tenantID(t, pool, a))
	mustExec(`INSERT INTO pricing_settings (tenant_id, metal, price_mode, fixed_rate_paise_g) VALUES ($1, 'gold', 'fixed', 7400000)`, tenantID(t, pool, b))

	got, ok := d.Display(ctx, a, Gold, 7_500_000)
	if !ok || got.Mode != "dynamic" || got.RatePaiseG != 7_879_500 {
		t.Fatalf("A: %+v %v", got, ok)
	}
	got, ok = d.Display(ctx, b, Gold, 7_500_000)
	if !ok || got.Mode != "fixed" || got.RatePaiseG != 7_400_000 {
		t.Fatalf("B: %+v %v", got, ok)
	}
	if _, ok := d.Display(ctx, a, Silver, 9_000); ok {
		t.Fatal("A has no silver settings")
	}
	if _, ok := d.Display(ctx, c, Gold, 7_500_000); ok {
		t.Fatal("C has no settings at all")
	}

	// Settings are cached for the TTL, then reloaded.
	clock := time.Now()
	d.now = func() time.Time { return clock }
	mustExec(`UPDATE pricing_settings SET margin_value = 0, gst_enabled = false WHERE tenant_id = $1`, tenantID(t, pool, a))
	if got, _ := d.Display(ctx, a, Gold, 7_500_000); got.RatePaiseG != 7_879_500 {
		t.Fatalf("settings should still be cached: %+v", got)
	}
	clock = clock.Add(31 * time.Second)
	if got, _ := d.Display(ctx, a, Gold, 7_500_000); got.RatePaiseG != 7_500_000 {
		t.Fatalf("settings should have reloaded: %+v", got)
	}
}
