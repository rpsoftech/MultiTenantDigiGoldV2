// Package testutil provides database fixtures for tests.
package testutil

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

// DB is a throwaway migrated database.
type DB struct {
	// Admin connects as the owner and bypasses row-level security. Use it to seed data.
	Admin *pgxpool.Pool
	// App connects through the restricted application role, exactly like the running API.
	App *db.Pool
	// URL is the connection string of this database as the owner. Pass it as DATABASE_URL with the role digigold_app.
	URL string
}

// MigrationsDir is the repository migration directory.
func MigrationsDir() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "db", "migrations")
}

// NewDB creates a database with every migration applied, as a copy of a shared template, and drops it when the test
// ends.
// Without TEST_DATABASE_URL the test is skipped, unless REQUIRE_TEST_DB is set, which makes it fail.
func NewDB(t testing.TB) *DB {
	t.Helper()
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		if os.Getenv("REQUIRE_TEST_DB") != "" {
			t.Fatal("TEST_DATABASE_URL is not set")
		}
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()

	admin, err := pgxpool.New(ctx, base)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	template, err := templateDB(ctx, admin, base)
	if err != nil {
		admin.Close()
		t.Fatalf("template database: %v", err)
	}
	name := "t_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE "+template); err != nil {
		admin.Close()
		t.Fatalf("create database: %v", err)
	}
	// Registered before anything else can fail, so no failure leaves the database behind. Cleanups run last in first
	// out: the pools opened below are closed before the drop.
	t.Cleanup(func() {
		cctx, c := context.WithTimeout(context.Background(), 30*time.Second)
		defer c()
		_, _ = admin.Exec(cctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", name))
		admin.Close()
	})
	// A throwaway database has nothing to keep through a server crash, so commits do not wait for the disk. Readers
	// see the same as before.
	if _, err := admin.Exec(ctx, "ALTER DATABASE "+name+" SET synchronous_commit = off"); err != nil {
		t.Fatalf("configure database: %v", err)
	}
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	testURL := u.String()

	owner, err := db.Connect(ctx, testURL, "")
	if err != nil {
		t.Fatalf("connect test db: %v", err)
	}
	t.Cleanup(owner.Close)
	app, err := db.Connect(ctx, testURL, "digigold_app")
	if err != nil {
		t.Fatalf("connect app role: %v", err)
	}

	t.Cleanup(app.Close)
	return &DB{Admin: owner.Raw(), App: app, URL: testURL}
}

// Tenant is a seeded tenant.
type Tenant struct {
	ID     int64
	UUID   string
	Domain string
}

// SeedTenant inserts a tenant with one domain and a customer-free state.
func (d *DB) SeedTenant(t testing.TB, name, domain, status string) Tenant {
	t.Helper()
	ctx := context.Background()
	var tn Tenant
	err := d.Admin.QueryRow(ctx,
		"INSERT INTO tenants (name, status) VALUES ($1, $2::tenant_status_t) RETURNING id, uuid::text", name, status).
		Scan(&tn.ID, &tn.UUID)
	if err != nil {
		t.Fatalf("seed tenant: %v", err)
	}
	if _, err := d.Admin.Exec(ctx,
		"INSERT INTO tenant_domains (tenant_id, domain, is_primary) VALUES ($1, $2, true)", tn.ID, domain); err != nil {
		t.Fatalf("seed domain: %v", err)
	}
	tn.Domain = domain
	return tn
}

// SeedCustomer inserts a customer for a tenant and returns its internal id.
func (d *DB) SeedCustomer(t testing.TB, tenantID int64, phone string) int64 {
	t.Helper()
	var id int64
	if err := d.Admin.QueryRow(context.Background(),
		"INSERT INTO customers (tenant_id, phone) VALUES ($1, $2) RETURNING id", tenantID, phone).Scan(&id); err != nil {
		t.Fatalf("seed customer: %v", err)
	}
	return id
}
