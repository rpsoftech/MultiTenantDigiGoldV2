package backup

import (
	"bytes"
	"context"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// The steps of docs/backups.md: restore into a new database, run the migrations, start the api as digigold_app.
func TestRestoredDatabaseWorksForTheAPIRole(t *testing.T) {
	needPgClient(t)
	d := testutil.NewDB(t)
	d.SeedTenant(t, "Shop", "shop.example.com", "active")
	ctx := context.Background()
	dump, err := PgDump{URL: d.URL}.Dump(ctx)
	if err != nil {
		t.Fatal(err)
	}

	name := "restored_" + strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	if _, err := d.Admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = d.Admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)") })
	u, err := url.Parse(d.URL)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	env, err := pgEnv(u.String())
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("pg_restore", "--dbname="+name, "--no-owner", "--exit-on-error")
	cmd.Env, cmd.Stdin = env, bytes.NewReader(dump)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("pg_restore: %v %s", err, out)
	}

	owner, err := db.Connect(ctx, u.String(), "")
	if err != nil {
		t.Fatal(err)
	}
	defer owner.Close()
	if _, err := db.Migrate(ctx, owner, os.DirFS(testutil.MigrationsDir())); err != nil {
		t.Fatal(err)
	}
	app, err := db.Connect(ctx, u.String(), "digigold_app")
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()

	// The api role has the same rights in the restored database as in the original, no more and no less: on tables,
	// single columns, sequences, functions, schemas and the default rights of later tables.
	const rights = `SELECT COALESCE(string_agg(x, ',' ORDER BY x), '') FROM (
		SELECT n.nspname || '.' || c.relname || ':' || p.priv AS x
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		CROSS JOIN (VALUES ('SELECT'), ('INSERT'), ('UPDATE'), ('DELETE')) p(priv)
		WHERE c.relkind IN ('r', 'p', 'v') AND n.nspname IN ('public', 'changelog')
			AND has_table_privilege('digigold_app', c.oid, p.priv)
		UNION ALL
		SELECT n.nspname || '.' || c.relname || '.' || a.attname || ':UPDATE'
		FROM pg_attribute a JOIN pg_class c ON c.oid = a.attrelid JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r', 'p') AND a.attnum > 0 AND NOT a.attisdropped AND n.nspname IN ('public', 'changelog')
			AND has_column_privilege('digigold_app', c.oid, a.attnum, 'UPDATE')
		UNION ALL
		SELECT n.nspname || '.' || c.relname || ':USAGE'
		FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname IN ('public', 'changelog')
			AND CASE WHEN c.relkind = 'S' THEN has_sequence_privilege('digigold_app', c.oid, 'USAGE') ELSE false END
		UNION ALL
		SELECT p.oid::regprocedure::text || ':EXECUTE'
		FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace
		WHERE n.nspname IN ('public', 'changelog') AND has_function_privilege('digigold_app', p.oid, 'EXECUTE')
		UNION ALL
		SELECT n.nspname || ':USAGE' FROM pg_namespace n
		WHERE n.nspname IN ('public', 'changelog') AND has_schema_privilege('digigold_app', n.oid, 'USAGE')
		UNION ALL
		SELECT 'default:' || defaclobjtype::text || ':' || defaclacl::text FROM pg_default_acl
	) r`
	var want, got string
	if err := d.Admin.QueryRow(ctx, rights).Scan(&want); err != nil {
		t.Fatal(err)
	}
	if err := owner.Raw().QueryRow(ctx, rights).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if want == "" || got != want {
		t.Errorf("rights of the api role differ: %d in the original, %d restored", strings.Count(want, ":"), strings.Count(got, ":"))
	}
	var n int
	if err := app.Raw().QueryRow(ctx, `SELECT count(*) FROM tenants`).Scan(&n); err != nil {
		t.Errorf("the api role cannot read the restored database: %v", err)
	}
}
