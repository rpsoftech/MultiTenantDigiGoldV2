package tenancy_test

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

func countCustomers(t *testing.T, d *testutil.DB, ctx context.Context) int {
	t.Helper()
	var n int
	err := d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT count(*) FROM customers").Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func TestRLSReadsAreTenantScoped(t *testing.T) {
	d := testutil.NewDB(t)
	a := d.SeedTenant(t, "A", "a.example.test", "active")
	b := d.SeedTenant(t, "B", "b.example.test", "active")
	d.SeedCustomer(t, a.ID, "9000000001")
	d.SeedCustomer(t, a.ID, "9000000002")
	d.SeedCustomer(t, b.ID, "9000000001") // same phone in another tenant is a different customer

	if n := countCustomers(t, d, db.WithTenantID(context.Background(), a.ID)); n != 2 {
		t.Fatalf("tenant A sees %d customers, want 2", n)
	}
	if n := countCustomers(t, d, db.WithTenantID(context.Background(), b.ID)); n != 1 {
		t.Fatalf("tenant B sees %d customers, want 1", n)
	}
	// A tenant id nobody owns sees nothing.
	if n := countCustomers(t, d, db.WithTenantID(context.Background(), 999999)); n != 0 {
		t.Fatalf("unknown tenant sees %d customers", n)
	}
}

func TestRLSNoTenantSeesNothingAndDoesNotError(t *testing.T) {
	d := testutil.NewDB(t)
	a := d.SeedTenant(t, "A", "a.example.test", "active")
	d.SeedCustomer(t, a.ID, "9000000001")
	// Run a tenant tx first so the session variable exists but is empty afterwards.
	countCustomers(t, d, db.WithTenantID(context.Background(), a.ID))

	err := d.App.WithTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
		var n int
		if err := tx.QueryRow(ctx, "SELECT count(*) FROM customers").Scan(&n); err != nil {
			return err
		}
		if n != 0 {
			t.Fatalf("saw %d rows with no tenant", n)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRLSWritesCannotCrossTenants(t *testing.T) {
	d := testutil.NewDB(t)
	a := d.SeedTenant(t, "A", "a.example.test", "active")
	b := d.SeedTenant(t, "B", "b.example.test", "active")
	victim := d.SeedCustomer(t, b.ID, "9000000009")
	ctx := db.WithTenantID(context.Background(), a.ID)

	// Insert into another tenant is rejected by the policy check.
	err := d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "INSERT INTO customers (tenant_id, phone) VALUES ($1, '9000000010')", b.ID)
		return err
	})
	var pgErr *pgconn.PgError
	if err == nil {
		t.Fatal("cross tenant insert must fail")
	}
	if !asPg(err, &pgErr) || pgErr.Code != "42501" {
		t.Fatalf("want row level security violation, got %v", err)
	}

	// Update and delete of another tenant's row touch nothing.
	err = d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		up, err := tx.Exec(ctx, "UPDATE customers SET first_name = 'x' WHERE id = $1", victim)
		if err != nil {
			return err
		}
		del, err := tx.Exec(ctx, "DELETE FROM customers WHERE id = $1", victim)
		if err != nil {
			return err
		}
		if up.RowsAffected() != 0 || del.RowsAffected() != 0 {
			t.Fatalf("cross tenant write affected rows: %d %d", up.RowsAffected(), del.RowsAffected())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// Moving own row to another tenant is rejected too.
	own := d.SeedCustomer(t, a.ID, "9000000011")
	err = d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, "UPDATE customers SET tenant_id = $1 WHERE id = $2", b.ID, own)
		return err
	})
	if err == nil {
		t.Fatal("moving a row to another tenant must fail")
	}
}

func TestRLSLedgerAndViewAreTenantScoped(t *testing.T) {
	d := testutil.NewDB(t)
	a := d.SeedTenant(t, "A", "a.example.test", "active")
	b := d.SeedTenant(t, "B", "b.example.test", "active")
	seedLedger(t, d, a.ID, "9000000001", 1000)
	seedLedger(t, d, b.ID, "9000000002", 5000)

	sum := func(id int64) int64 {
		var s int64
		ctx := db.WithTenantID(context.Background(), id)
		err := d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT coalesce(sum(balance_mg), 0) FROM wallet_balances").Scan(&s)
		})
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if got := sum(a.ID); got != 1000 {
		t.Fatalf("A balance %d", got)
	}
	if got := sum(b.ID); got != 5000 {
		t.Fatalf("B balance %d", got)
	}
}

func seedLedger(t *testing.T, d *testutil.DB, tenantID int64, phone string, mg int64) {
	t.Helper()
	ctx := context.Background()
	cust := d.SeedCustomer(t, tenantID, phone)
	var wallet, txn int64
	if err := d.Admin.QueryRow(ctx, "INSERT INTO wallets (tenant_id, customer_id, metal) VALUES ($1,$2,'gold') RETURNING id", tenantID, cust).Scan(&wallet); err != nil {
		t.Fatal(err)
	}
	if err := d.Admin.QueryRow(ctx, `INSERT INTO transactions
		(tenant_id, customer_id, wallet_id, type, amount_paise, quantity_mg, rate_paise_g, ip, idempotency_key)
		VALUES ($1,$2,$3,'buy_counter',1,$4,1,'127.0.0.1',$5) RETURNING id`, tenantID, cust, wallet, mg, "k-"+phone).Scan(&txn); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Admin.Exec(ctx, `INSERT INTO ledger_entries (tenant_id, wallet_id, transaction_id, metal, quantity_mg, amount_paise)
		VALUES ($1,$2,$3,'gold',$4,1)`, tenantID, wallet, txn, mg); err != nil {
		t.Fatal(err)
	}
}

func TestRLSTenantsTableHidesOtherTenants(t *testing.T) {
	d := testutil.NewDB(t)
	a := d.SeedTenant(t, "A", "a.example.test", "active")
	d.SeedTenant(t, "B", "b.example.test", "active")
	ctx := db.WithTenantID(context.Background(), a.ID)
	var n int
	err := d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT count(*) FROM tenants").Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("tenant A sees %d tenants", n)
	}
}
