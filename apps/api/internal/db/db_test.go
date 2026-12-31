package db_test

import (
	"context"
	"errors"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

func TestTenantIDContext(t *testing.T) {
	if _, ok := db.TenantID(context.Background()); ok {
		t.Fatal("empty context must have no tenant")
	}
	if _, ok := db.TenantID(db.WithTenantID(context.Background(), 0)); ok {
		t.Fatal("zero id must not count as a tenant")
	}
	id, ok := db.TenantID(db.WithTenantID(context.Background(), 7))
	if !ok || id != 7 {
		t.Fatalf("got %d %v", id, ok)
	}
}

func TestWithTenantTxFailsClosedWithoutTenant(t *testing.T) {
	d := testutil.NewDB(t)
	err := d.App.WithTenantTx(context.Background(), func(context.Context, pgx.Tx) error {
		t.Fatal("fn must not run")
		return nil
	})
	if !errors.Is(err, db.ErrNoTenant) {
		t.Fatalf("got %v", err)
	}
}

func TestWithTenantTxSetsAndClearsTenant(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := db.WithTenantID(context.Background(), 42)
	err := d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var v string
		if err := tx.QueryRow(ctx, "SELECT current_setting('app.tenant_id')").Scan(&v); err != nil {
			return err
		}
		if v != "42" {
			t.Fatalf("tenant in tx = %q", v)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	// The setting must not survive the transaction on a reused connection.
	var v string
	if err := d.App.Raw().QueryRow(context.Background(), "SELECT coalesce(current_setting('app.tenant_id', true), '')").Scan(&v); err != nil {
		t.Fatal(err)
	}
	if v != "" {
		t.Fatalf("tenant leaked after commit: %q", v)
	}
}

func TestWithTxRollsBackOnError(t *testing.T) {
	d := testutil.NewDB(t)
	boom := errors.New("boom")
	err := d.App.WithTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "INSERT INTO terms_versions (version, body_url) VALUES ('v1', 'u')"); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
	var n int
	if err := d.Admin.QueryRow(context.Background(), "SELECT count(*) FROM terms_versions").Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Fatalf("rows survived rollback: %d", n)
	}
}

func TestCancelledContextStopsQuery(t *testing.T) {
	d := testutil.NewDB(t)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	err := d.App.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "SELECT pg_sleep(5)")
		return err
	})
	if err == nil {
		t.Fatal("expected deadline error")
	}
	// The pool must still be usable.
	if err := d.App.Ping(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestMigrateIdempotentAndChecksum(t *testing.T) {
	d := testutil.NewDB(t) // already applied the real migrations once
	ctx := context.Background()
	done, err := db.Migrate(ctx, d.App, osDirFS(t))
	if err != nil {
		t.Fatal(err)
	}
	if len(done) != 0 {
		t.Fatalf("second run applied %v", done)
	}

	fs := fstest.MapFS{"0001_core.sql": {Data: []byte("SELECT 1;")}}
	if _, err := db.Migrate(ctx, d.App, fs); err == nil {
		t.Fatal("changed migration must be rejected")
	}
}

func TestMigrateAppliesNewFileInOrderAndRollsBackFailure(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	real := osDirFS(t)
	fs := fstest.MapFS{}
	entries, _ := readAll(real)
	for k, v := range entries {
		fs[k] = &fstest.MapFile{Data: v}
	}
	fs["9998_ok.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE mig_ok (a int);")}
	fs["9999_bad.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE mig_half (a int); SELECT nope;")}
	done, err := db.Migrate(ctx, d.App, fs)
	if err == nil {
		t.Fatal("bad migration must fail")
	}
	if len(done) != 1 || done[0] != "9998_ok" {
		t.Fatalf("done = %v", done)
	}
	var exists bool
	if err := d.Admin.QueryRow(ctx, "SELECT to_regclass('mig_half') IS NOT NULL").Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatal("failed migration was not rolled back")
	}
}

func TestAppRoleCannotTouchLedger(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	for _, q := range []string{
		"UPDATE ledger_entries SET quantity_mg = 0",
		"DELETE FROM ledger_entries",
		"TRUNCATE ledger_entries",
		"SELECT * FROM schema_migrations",
	} {
		if _, err := d.App.Raw().Exec(ctx, q); err == nil {
			t.Fatalf("app role must not run %q", q)
		}
	}
}
