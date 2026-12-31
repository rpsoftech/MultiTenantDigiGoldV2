package vendorapp

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
)

// These tests talk to the database as the application role, the way the service does, and check that
// row-level security alone keeps tenants apart, whatever the queries say.
func TestTenantIsolationInTheDatabase(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a, b := h.tenant("A", "active"), h.tenant("B", "active")
	h.rate(Gold, 7_500_000)
	h.call(a, "POST", "/v1/orders", OrderRequest{Metal: Gold, QuantityMg: 100}, idem("key-iso-0001"))
	h.seedPurchase(a, day(-4), Gold, 1000, 7_500_000)
	if _, _, err := h.svc.GenerateSettlement(ctx, "op", a.ID, day(-5), day(-2)); err != nil {
		t.Fatal(err)
	}

	tables := []string{"vendor_clients", "vendor_purchases", "vendor_settlements", "vendor_settlement_lines"}
	countAs := func(tenant int64, table string) int {
		t.Helper()
		var n int
		err := h.svc.Store.run(ctx, scope{tenantID: tenant}, func(tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n) // no tenant filter on purpose
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, table := range tables {
		if n := countAs(a.ID, table); n == 0 {
			t.Errorf("%s: A sees nothing", table)
		}
		if n := countAs(b.ID, table); table == "vendor_clients" && n != 1 || table != "vendor_clients" && n != 0 {
			t.Errorf("%s: B sees %d rows", table, n)
		}
		if n := countAs(0, table); n != 0 {
			t.Errorf("%s: no tenant sees %d rows", table, n)
		}
	}
	// B cannot write into A either.
	err := h.svc.Store.inTenant(ctx, b.ID, func(tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO vendor_settlements (tenant_id, period_start, period_end, order_count, total_amount_paise)
			VALUES ($1, '2020-01-01', '2020-01-02', 0, 0)`, a.ID)
		return err
	})
	if err == nil {
		t.Error("B wrote a row for A")
	}
	err = h.svc.Store.inTenant(ctx, b.ID, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, "UPDATE vendor_clients SET active = false")
		if err == nil && tag.RowsAffected() != 1 {
			t.Errorf("B revoked %d credentials, only its own is allowed", tag.RowsAffected())
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if r := h.call(a, "GET", "/v1/orders", nil, nil); r.Status != 200 {
		t.Error("A's credential was revoked by B")
	}
}

func TestCredentialLookupRevealsOnlyOneRow(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a, b := h.tenant("A", "active"), h.tenant("B", "active")
	var keys []string
	err := h.svc.Store.run(ctx, scope{lookupKey: a.KeyID}, func(tx pgx.Tx) error {
		rows, err := tx.Query(ctx, "SELECT key_id FROM vendor_clients")
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				return err
			}
			keys = append(keys, k)
		}
		return rows.Err()
	})
	if err != nil || len(keys) != 1 || keys[0] != a.KeyID || keys[0] == b.KeyID {
		t.Fatalf("%v %v", keys, err)
	}
	// The lookup grants no access to other tenant tables.
	h.seedPurchase(a, day(-3), Gold, 5, 7_500_000)
	var n int
	_ = h.svc.Store.run(ctx, scope{lookupKey: a.KeyID}, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT count(*) FROM vendor_purchases").Scan(&n)
	})
	if n != 0 {
		t.Fatalf("lookup exposed %d purchases", n)
	}
}

func TestOperatorScopeListsTenantsAndNothingElse(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a := h.tenant("A", "active")
	h.tenant("B", "suspended")
	h.seedPurchase(a, day(-3), Gold, 5, 7_500_000)
	list, err := h.svc.Tenants(ctx)
	if err != nil || len(list) != 2 {
		t.Fatalf("%v %v", list, err)
	}
	var n int
	_ = h.svc.Store.inOperator(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT count(*) FROM vendor_purchases").Scan(&n)
	})
	if n != 0 {
		t.Fatalf("operator scope reads %d purchases", n)
	}
	// Outside operator scope the tenants table stays closed.
	_ = h.svc.Store.inGlobal(ctx, func(tx pgx.Tx) error {
		return tx.QueryRow(ctx, "SELECT count(*) FROM tenants").Scan(&n)
	})
	if n != 0 {
		t.Fatalf("global scope reads %d tenants", n)
	}
	if _, err := h.svc.TenantByUUID(ctx, "00000000-0000-0000-0000-000000000000"); err != ErrNotFound {
		t.Fatal(err)
	}
	if err := h.svc.Store.inTenant(ctx, 0, func(pgx.Tx) error { return nil }); err != ErrNoTenant {
		t.Fatal("tenant 0 must fail closed")
	}
}

func TestTenantScopeDoesNotLeakAcrossPooledConnections(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a := h.tenant("A", "active")
	h.seedPurchase(a, day(-3), Gold, 5, 7_500_000)
	pool := h.app
	pool.Config() // same pool, force reuse of one connection
	for i := 0; i < 5; i++ {
		_ = h.svc.Store.inTenant(ctx, a.ID, func(tx pgx.Tx) error { return nil })
		var n int
		c, err := pool.Acquire(ctx)
		if err != nil {
			t.Fatal(err)
		}
		err = c.QueryRow(ctx, "SELECT count(*) FROM vendor_purchases").Scan(&n)
		c.Release()
		if err != nil || n != 0 {
			t.Fatalf("round %d: %d rows visible on a bare pooled connection (%v)", i, n, err)
		}
	}
}
