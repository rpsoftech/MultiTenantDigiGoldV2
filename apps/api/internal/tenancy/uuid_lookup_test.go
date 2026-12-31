package tenancy_test

import (
	"context"
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// The lookup opens exactly one tenant row, and only inside its own transaction.
func TestUUIDLookupShowsOneTenant(t *testing.T) {
	d := testutil.NewDB(t)
	a := d.SeedTenant(t, "A", "a.example.test", "active")
	d.SeedTenant(t, "B", "b.example.test", "active")
	ctx := context.Background()

	got, err := tenancy.PGStore{Pool: d.App}.ByUUID(ctx, a.UUID)
	if err != nil || got.ID != a.ID || got.Name != "A" {
		t.Fatalf("ByUUID: %+v %v", got, err)
	}
	if _, err := (tenancy.PGStore{Pool: d.App}).ByUUID(ctx, "0f8b6c52-3a1e-4d9b-8a57-2c4f1e9d7b10"); !errors.Is(err, tenancy.ErrNotFound) {
		t.Fatalf("unknown uuid: %v", err)
	}

	// The counts are checked outside the transactions: failing inside one would leave it open.
	count := func(lookup string) (n int) {
		t.Helper()
		err := d.App.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			if lookup != "" {
				if _, err := tx.Exec(ctx, "SELECT set_config('app.lookup_uuid', $1, true)", lookup); err != nil {
					return err
				}
			}
			return tx.QueryRow(ctx, "SELECT count(*) FROM tenants").Scan(&n)
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(a.UUID); n != 1 {
		t.Fatalf("saw %d tenants during the lookup, want 1", n)
	}
	if n := count(""); n != 0 {
		t.Fatalf("saw %d tenants after the lookup", n)
	}
}
