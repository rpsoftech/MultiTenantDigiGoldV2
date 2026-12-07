package vendorapp

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

// seedPurchase inserts a purchase on a given India date at noon, bypassing the API (which stamps today).
func (h *harness) seedPurchase(f tenantFx, date, metal string, mg, ratePaiseG int64) int64 {
	h.t.Helper()
	ctx := context.Background()
	var rateID int64
	if err := h.admin.QueryRow(ctx, "SELECT id FROM vendor_rates WHERE metal = $1::metal_t AND rate_paise_g = $2 LIMIT 1", metal, ratePaiseG).Scan(&rateID); err != nil {
		if err := h.admin.QueryRow(ctx, "INSERT INTO vendor_rates (metal, rate_paise_g, as_of, published_by) VALUES ($1::metal_t, $2, now(), 'seed') RETURNING id", metal, ratePaiseG).Scan(&rateID); err != nil {
			h.t.Fatal(err)
		}
	}
	var clientID int64
	if err := h.admin.QueryRow(ctx, "SELECT id FROM vendor_clients WHERE key_id = $1", f.KeyID).Scan(&clientID); err != nil {
		h.t.Fatal(err)
	}
	at := date + " 12:00:00+05:30"
	var id int64
	err := h.admin.QueryRow(ctx, `INSERT INTO vendor_purchases (tenant_id, client_id, idempotency_key, request_hash, metal, quantity_mg,
		rate_id, rate_paise_g, amount_paise, created_at) VALUES ($1,$2,$3,$4,$5::metal_t,$6,$7,$8,$9,$10::timestamptz) RETURNING id`,
		f.ID, clientID, fmt.Sprintf("seed-%s-%d-%d", date, mg, time.Now().UnixNano()), make([]byte, 32), metal, mg, rateID, ratePaiseG,
		AmountPaise(mg, ratePaiseG), at).Scan(&id)
	if err != nil {
		h.t.Fatal(err)
	}
	return id
}

func day(offset int) string { return time.Now().In(ist).AddDate(0, 0, offset).Format(dateLayout) }

func TestSettlementTotals(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a, b := h.tenant("A", "active"), h.tenant("B", "active")

	// Tenant A: three gold and one silver order across three days, one order outside the period.
	h.seedPurchase(a, day(-5), Gold, 1000, 7_500_000)  // 7,500,000
	h.seedPurchase(a, day(-4), Gold, 2500, 7_400_000)  // 18,500,000
	h.seedPurchase(a, day(-4), Gold, 1, 7_333_333)     // 7,333 (rounds down)
	h.seedPurchase(a, day(-3), Silver, 50_000, 90_000) // 4,500,000
	h.seedPurchase(a, day(-9), Gold, 777, 7_500_000)   // before the period
	h.seedPurchase(a, day(-1), Gold, 888, 7_500_000)   // after the period
	h.seedPurchase(b, day(-4), Gold, 4000, 7_500_000)  // another tenant, never counted

	st, created, err := h.svc.GenerateSettlement(ctx, "op", a.ID, day(-5), day(-2))
	if err != nil || !created {
		t.Fatalf("%v created=%v", err, created)
	}
	wantTotal := int64(7_500_000 + 18_500_000 + 7_333 + 4_500_000)
	if st.OrderCount != 4 || st.TotalAmountPaise != wantTotal || st.PeriodStart != day(-5) || st.PeriodEnd != day(-2) {
		t.Fatalf("%+v want total %d", st, wantTotal)
	}
	if len(st.Lines) != 2 {
		t.Fatalf("lines %+v", st.Lines)
	}
	gold, silver := st.Lines[0], st.Lines[1]
	if gold.Metal != Gold || gold.OrderCount != 3 || gold.QuantityMg != 3501 || gold.AmountPaise != 7_500_000+18_500_000+7_333 {
		t.Errorf("gold %+v", gold)
	}
	if silver.Metal != Silver || silver.OrderCount != 1 || silver.QuantityMg != 50_000 || silver.AmountPaise != 4_500_000 {
		t.Errorf("silver %+v", silver)
	}
	var lineSum int64
	for _, l := range st.Lines {
		lineSum += l.AmountPaise
	}
	if lineSum != st.TotalAmountPaise {
		t.Errorf("lines %d do not add up to total %d", lineSum, st.TotalAmountPaise)
	}

	// Asking again returns the same statement and changes nothing.
	again, created, err := h.svc.GenerateSettlement(ctx, "op", a.ID, day(-5), day(-2))
	if err != nil || created || again.UUID != st.UUID || again.TotalAmountPaise != st.TotalAmountPaise || len(again.Lines) != 2 {
		t.Fatalf("%+v %v %v", again, created, err)
	}
	if n := h.count("vendor_settlements", "true"); n != 1 {
		t.Fatalf("settlements %d", n)
	}
	// Claimed orders carry the statement, the others stay open.
	if n := h.count("vendor_purchases", "settlement_id IS NOT NULL"); n != 4 {
		t.Fatalf("claimed %d", n)
	}
	if n := h.count("vendor_purchases", "settlement_id IS NULL"); n != 3 {
		t.Fatalf("open %d", n)
	}

	// An overlapping period never counts a claimed order twice.
	over, created, err := h.svc.GenerateSettlement(ctx, "op", a.ID, day(-9), day(-1))
	if err != nil || !created || over.OrderCount != 1 || over.TotalAmountPaise != AmountPaise(777, 7_500_000) {
		t.Fatalf("overlap %+v %v %v", over, created, err)
	}
	// An empty period is a valid statement of zero.
	empty, _, err := h.svc.GenerateSettlement(ctx, "op", a.ID, day(-30), day(-20))
	if err != nil || empty.OrderCount != 0 || empty.TotalAmountPaise != 0 || len(empty.Lines) != 0 {
		t.Fatalf("empty %+v %v", empty, err)
	}

	// Tenant B has its own statement with its own total.
	sb, _, err := h.svc.GenerateSettlement(ctx, "op", b.ID, day(-5), day(-2))
	if err != nil || sb.OrderCount != 1 || sb.TotalAmountPaise != 30_000_000 {
		t.Fatalf("B %+v %v", sb, err)
	}

	// Read back through the signed API, per tenant.
	var list struct{ Settlements []Settlement }
	h.call(a, "GET", "/v1/settlements", nil, nil).json(t, &list)
	if len(list.Settlements) != 3 {
		t.Fatalf("A statements %d", len(list.Settlements))
	}
	var got Settlement
	r := h.call(a, "GET", "/v1/settlements/"+st.UUID, nil, nil)
	r.json(t, &got)
	if r.Status != 200 || got.TotalAmountPaise != st.TotalAmountPaise || len(got.Lines) != 2 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	if r := h.call(b, "GET", "/v1/settlements/"+st.UUID, nil, nil); r.Status != 404 {
		t.Fatalf("B read A's statement: %d", r.Status)
	}
	if r := h.call(a, "GET", "/v1/settlements/not-a-uuid", nil, nil); r.Status != 404 {
		t.Fatalf("bad id: %d", r.Status)
	}
	// The order shows which statement settled it.
	var orders struct{ Orders []Order }
	h.call(a, "GET", "/v1/orders?limit=100", nil, nil).json(t, &orders)
	settled := 0
	for _, o := range orders.Orders {
		if o.SettlementID != nil {
			settled++
		}
	}
	if settled != 5 {
		t.Fatalf("orders showing a statement: %d", settled)
	}
}

func TestSettlementPeriodRules(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a := h.tenant("A", "active")
	cases := map[string][2]string{
		"end after today":    {day(-2), day(1)},
		"start after end":    {day(-1), day(-3)},
		"empty period":       {day(-3), day(-3)},
		"not a date":         {"yesterday", day(-1)},
		"time not date":      {day(-3) + "T00:00:00Z", day(-1)},
		"longer than a year": {day(-400), day(-1)},
	}
	for name, p := range cases {
		if _, _, err := h.svc.GenerateSettlement(ctx, "op", a.ID, p[0], p[1]); err == nil {
			t.Errorf("%s accepted", name)
		}
	}
	// Ending today is fine: today's orders are not in an end exclusive period.
	if _, _, err := h.svc.GenerateSettlement(ctx, "op", a.ID, day(-1), day(0)); err != nil {
		t.Errorf("ending today: %v", err)
	}
	if n := h.count("vendor_settlements", "true"); n != 1 {
		t.Errorf("statements %d", n)
	}
}

func TestOrdersPlacedTodayAreNotInAnyStatementYet(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	h.rate(Gold, 7_500_000)
	h.call(a, "POST", "/v1/orders", OrderRequest{Metal: Gold, QuantityMg: 100}, idem("key-today-01"))
	st, _, err := h.svc.GenerateSettlement(context.Background(), "op", a.ID, day(-3), day(0))
	if err != nil || st.OrderCount != 0 {
		t.Fatalf("%+v %v", st, err)
	}
	if n := h.count("vendor_purchases", "settlement_id IS NULL"); n != 1 {
		t.Fatalf("open orders %d", n)
	}
}

func TestSettlementsAreImmutable(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a := h.tenant("A", "active")
	h.seedPurchase(a, day(-4), Gold, 1000, 7_500_000)
	if _, _, err := h.svc.GenerateSettlement(ctx, "op", a.ID, day(-5), day(-2)); err != nil {
		t.Fatal(err)
	}
	for _, sql := range []string{
		"UPDATE vendor_settlements SET total_amount_paise = 1",
		"DELETE FROM vendor_settlements",
		"UPDATE vendor_settlement_lines SET amount_paise = 1",
		"DELETE FROM vendor_settlement_lines",
		"TRUNCATE vendor_settlement_lines",
		"UPDATE vendor_purchases SET settlement_id = NULL", // a claimed order cannot be released
		"UPDATE vendor_purchases SET settlement_id = 999",
	} {
		if _, err := h.admin.Exec(ctx, sql); err == nil {
			t.Errorf("owner could run %q", sql)
		}
		// As the application role inside the tenant, so row-level security does not hide the rows.
		err := h.svc.Store.inTenant(ctx, a.ID, func(tx pgx.Tx) error {
			_, err := tx.Exec(ctx, sql)
			return err
		})
		if err == nil {
			t.Errorf("app role could run %q", sql)
		}
	}
}

func TestSettlementRollsBackWhole(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a := h.tenant("A", "active")
	h.seedPurchase(a, day(-4), Gold, 1000, 7_500_000)
	// Break the line insert: a rejected insert must leave the order unclaimed and no header behind.
	if _, err := h.admin.Exec(ctx, `ALTER TABLE vendor_settlement_lines ADD CONSTRAINT never CHECK (amount_paise < 0)`); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.svc.GenerateSettlement(ctx, "op", a.ID, day(-5), day(-2)); err == nil {
		t.Fatal("expected failure")
	}
	if h.count("vendor_settlements", "true") != 0 || h.count("vendor_purchases", "settlement_id IS NOT NULL") != 0 {
		t.Fatal("partial settlement left behind")
	}
}
