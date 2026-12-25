package tenancy_test

import (
	"context"
	"io/fs"
	"net/url"
	"os"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

const verificationMigration = "0047_domain_verification.sql"

// Domains written before verification existed have no verified_at. They must still open their shop after the
// migration, also on a server whose database owner is not a superuser and is held by row-level security.
func TestDomainsFromBeforeVerificationKeepWorking(t *testing.T) {
	base := os.Getenv("TEST_DATABASE_URL")
	if base == "" {
		if os.Getenv("REQUIRE_TEST_DB") != "" {
			t.Fatal("TEST_DATABASE_URL is not set")
		}
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, base)
	if err != nil {
		t.Fatal(err)
	}
	name := "m_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	owner := name + "_owner"
	exec := func(c *pgx.Conn, sql string, args ...any) {
		t.Helper()
		if _, err := c.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec(admin, "CREATE DATABASE "+name)
	t.Cleanup(func() {
		_, _ = admin.Exec(ctx, "DROP DATABASE "+name+" WITH (FORCE)")
		_, _ = admin.Exec(ctx, "DROP ROLE IF EXISTS "+owner)
		_ = admin.Close(ctx)
	})
	u, err := url.Parse(base)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	pool, err := db.Connect(ctx, u.String(), "")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)

	all := os.DirFS(testutil.MigrationsDir())
	files, err := fs.Glob(all, "*.sql")
	if err != nil {
		t.Fatal(err)
	}
	before := fstest.MapFS{}
	for _, f := range files {
		if f >= verificationMigration {
			continue
		}
		body, err := fs.ReadFile(all, f)
		if err != nil {
			t.Fatal(err)
		}
		before[f] = &fstest.MapFile{Data: body}
	}
	if _, err := db.Migrate(ctx, pool, before); err != nil {
		t.Fatal(err)
	}
	c, err := pgx.Connect(ctx, u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close(ctx) }()
	exec(c, "INSERT INTO tenants (name) VALUES ('Old shop')")
	exec(c, "INSERT INTO tenant_domains (tenant_id, domain, is_primary) SELECT id, 'old.example.test', true FROM tenants")

	body, err := fs.ReadFile(all, verificationMigration)
	if err != nil {
		t.Fatal(err)
	}
	exec(c, "CREATE ROLE "+owner+" NOLOGIN NOSUPERUSER NOBYPASSRLS")
	exec(c, "ALTER TABLE tenant_domains OWNER TO "+owner)
	exec(c, "SET ROLE "+owner)
	exec(c, string(body))
	exec(c, "RESET ROLE")

	var unverified int
	if err := c.QueryRow(ctx, "SELECT count(*) FROM tenant_domains WHERE verified_at IS DISTINCT FROM created_at").Scan(&unverified); err != nil {
		t.Fatal(err)
	}
	if unverified != 0 {
		t.Fatalf("%d domains left without verified_at", unverified)
	}
	var forced bool
	if err := c.QueryRow(ctx, "SELECT relforcerowsecurity FROM pg_class WHERE oid = 'tenant_domains'::regclass").Scan(&forced); err != nil {
		t.Fatal(err)
	}
	if !forced {
		t.Fatal("row-level security is no longer forced on tenant_domains")
	}
	app, err := db.Connect(ctx, u.String(), "digigold_app")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	got, err := tenancy.PGStore{Pool: app}.ByDomain(ctx, "old.example.test")
	if err != nil || got.Name != "Old shop" {
		t.Fatalf("old domain: %+v %v", got, err)
	}
}
