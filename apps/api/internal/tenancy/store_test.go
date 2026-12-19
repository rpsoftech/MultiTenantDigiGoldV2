package tenancy_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

func TestPGStoreByDomain(t *testing.T) {
	d := testutil.NewDB(t)
	a := d.SeedTenant(t, "Shop A", "a.example.test", "active")
	b := d.SeedTenant(t, "Shop B", "b.example.test", "lapsed")
	store := tenancy.PGStore{Pool: d.App}
	ctx := context.Background()

	got, err := store.ByDomain(ctx, "a.example.test")
	if err != nil {
		t.Fatal(err)
	}
	if got.ID != a.ID || got.UUID != a.UUID || got.Name != "Shop A" || got.Status != tenancy.StatusActive {
		t.Fatalf("got %+v", got)
	}
	got, err = store.ByDomain(ctx, "b.example.test")
	if err != nil || got.ID != b.ID || got.Status != tenancy.StatusLapsed {
		t.Fatalf("got %+v %v", got, err)
	}
	if _, err := store.ByDomain(ctx, "missing.example.test"); !errors.Is(err, tenancy.ErrNotFound) {
		t.Fatalf("got %v", err)
	}
}

func TestPGStoreReturnsExportDate(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "Shop", "s.example.test", "lapsed")
	if _, err := d.Admin.Exec(context.Background(), "UPDATE tenants SET export_until = '2030-01-31' WHERE id = $1", tn.ID); err != nil {
		t.Fatal(err)
	}
	got, err := tenancy.PGStore{Pool: d.App}.ByDomain(context.Background(), "s.example.test")
	if err != nil {
		t.Fatal(err)
	}
	if got.ExportUntil == nil || got.ExportUntil.Format("2006-01-02") != "2030-01-31" {
		t.Fatalf("export_until = %v", got.ExportUntil)
	}
}

// Domain lookup must not become a way to list other tenants.
func TestLookupPolicyExposesOnlyTheNamedDomain(t *testing.T) {
	d := testutil.NewDB(t)
	d.SeedTenant(t, "A", "a.example.test", "active")
	d.SeedTenant(t, "B", "b.example.test", "active")
	ctx := context.Background()

	err := d.App.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.lookup_domain', 'a.example.test', true)"); err != nil {
			return err
		}
		var domains, tenants int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM tenant_domains").Scan(&domains); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM tenants").Scan(&tenants); err != nil {
			return err
		}
		if domains != 1 || tenants != 1 {
			t.Fatalf("lookup exposed domains=%d tenants=%d", domains, tenants)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// With no lookup domain and no tenant, nothing is visible.
	_ = d.App.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, "SELECT (SELECT count(*) FROM tenants) + (SELECT count(*) FROM tenant_domains)").Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Fatalf("rows visible without tenant: %d", n)
		}
		return nil
	})
}

func TestLookupPolicyIsReadOnly(t *testing.T) {
	d := testutil.NewDB(t)
	d.SeedTenant(t, "A", "a.example.test", "active")
	err := d.App.WithTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.lookup_domain', 'a.example.test', true)"); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, "UPDATE tenants SET name = 'hijack'")
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 0 {
			t.Fatalf("lookup policy allowed an update: %d", tag.RowsAffected())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
