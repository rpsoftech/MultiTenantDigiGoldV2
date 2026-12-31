package db_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing/pricingdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// Generated queries run on the transaction that WithTenantTx opened, so row-level security applies to them like
// to any other statement. These tests use the real generated code against the restricted application role.
func TestGeneratedQueriesAreTenantScoped(t *testing.T) {
	d := testutil.NewDB(t)
	a := d.SeedTenant(t, "A", "a.example.test", "active")
	b := d.SeedTenant(t, "B", "b.example.test", "active")
	custA := d.SeedCustomer(t, a.ID, "+911111111111")
	custB := d.SeedCustomer(t, b.ID, "+911111111111")
	var uuidA, uuidB string
	for id, dst := range map[int64]*string{custA: &uuidA, custB: &uuidB} {
		if err := d.Admin.QueryRow(context.Background(), "SELECT uuid::text FROM customers WHERE id = $1", id).Scan(dst); err != nil {
			t.Fatal(err)
		}
	}
	ctxA := db.WithTenantID(context.Background(), a.ID)

	t.Run("reads see only the own tenant", func(t *testing.T) {
		err := d.App.WithTenantTx(ctxA, func(ctx context.Context, tx pgx.Tx) error {
			q := pricingdb.New(tx)
			if got, err := q.GetCustomerByUUID(ctx, uuidA); err != nil || got.ID != custA {
				t.Errorf("own customer: %+v %v", got, err)
			}
			if _, err := q.GetCustomerByUUID(ctx, uuidB); !errors.Is(err, pgx.ErrNoRows) {
				t.Errorf("other tenant's customer must be invisible, got %v", err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("writes cannot reach another tenant", func(t *testing.T) {
		now := time.Now().UTC()
		err := d.App.WithTenantTx(ctxA, func(ctx context.Context, tx pgx.Tx) error {
			_, err := pricingdb.New(tx).InsertRateQuote(ctx, pricingdb.InsertRateQuoteParams{
				TenantID: b.ID, CustomerID: custB, Metal: pricingdb.MetalTGold, PriceMode: pricingdb.PriceModeTDynamic,
				BaseRatePaiseG: 100, MarginPaiseG: 0, GstPaiseG: 0, FinalRatePaiseG: 100, AmountPaise: 100, QuantityMg: 1,
				MarginType: pricingdb.MarginTypeTNone, CreatedAt: now, ExpiresAt: now.Add(2 * time.Minute)})
			return err
		})
		if err == nil {
			t.Fatal("a tenant A transaction wrote a tenant B row")
		}
	})

	t.Run("no tenant sees nothing", func(t *testing.T) {
		err := d.App.WithTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
			if _, err := pricingdb.New(tx).GetCustomerByUUID(ctx, uuidA); !errors.Is(err, pgx.ErrNoRows) {
				t.Errorf("a transaction without tenant saw a customer: %v", err)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	})

	t.Run("auth queries are scoped too", func(t *testing.T) {
		now := time.Now().UTC()
		err := d.App.WithTenantTx(ctxA, func(ctx context.Context, tx pgx.Tx) error {
			q := authdb.New(tx)
			if err := q.AddRateEvent(ctx, authdb.AddRateEventParams{TenantID: a.ID, Bucket: "x", Key: "k", CreatedAt: now}); err != nil {
				return err
			}
			// The tenant id in the arguments is not trusted: a row for tenant B is refused by the policy.
			if err := q.AddRateEvent(ctx, authdb.AddRateEventParams{TenantID: b.ID, Bucket: "x", Key: "k", CreatedAt: now}); err == nil {
				t.Error("tenant A inserted a rate event for tenant B")
			}
			return errors.New("rollback") // the failed insert poisoned the transaction anyway
		})
		if err == nil || err.Error() != "rollback" {
			t.Fatalf("got %v", err)
		}
		var n int
		if err := d.Admin.QueryRow(context.Background(), "SELECT count(*) FROM auth_rate_events WHERE tenant_id = $1", b.ID).Scan(&n); err != nil || n != 0 {
			t.Fatalf("tenant B rows: %d %v", n, err)
		}
	})
}
