package vendorapp

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"
)

func order(t *testing.T, r resp) Order {
	t.Helper()
	var o Order
	r.json(t, &o)
	return o
}

func TestPlaceOrderFillsAtLatestRate(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	h.rate(Gold, 7_500_000)

	r := h.call(a, "POST", "/v1/orders", OrderRequest{Metal: Gold, QuantityMg: 2500, Reference: "txn-1"}, idem("key-00001"))
	if r.Status != 201 || r.Header.Get("Idempotent-Replay") != "" {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	o := order(t, r)
	if o.Status != "filled" || o.Metal != Gold || o.QuantityMg != 2500 || o.RatePaiseG != 7_500_000 ||
		o.AmountPaise != 18_750_000 || o.Reference != "txn-1" || o.SettlementID != nil || o.UUID == "" {
		t.Fatalf("%+v", o)
	}
	if n := h.count("vendor_purchases", "true"); n != 1 {
		t.Fatalf("rows %d", n)
	}
	// Read it back.
	r = h.call(a, "GET", "/v1/orders/"+o.UUID, nil, nil)
	got := order(t, r)
	if r.Status != 200 || got.UUID != o.UUID || got.AmountPaise != o.AmountPaise || !got.RateAsOf.Equal(o.RateAsOf) {
		t.Fatalf("%d %+v", r.Status, got)
	}
	var list struct{ Orders []Order }
	h.call(a, "GET", "/v1/orders", nil, nil).json(t, &list)
	if len(list.Orders) != 1 || list.Orders[0].UUID != o.UUID {
		t.Fatalf("%+v", list)
	}
	for _, id := range []string{"00000000-0000-0000-0000-000000000000", "not-a-uuid"} {
		if r := h.call(a, "GET", "/v1/orders/"+id, nil, nil); r.Status != 404 {
			t.Errorf("%s: %d", id, r.Status)
		}
	}
}

func TestIdempotentReplayReturnsTheSameOrder(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	h.rate(Gold, 7_500_000)
	req := OrderRequest{Metal: Gold, QuantityMg: 1000, Reference: "r1"}

	first := h.call(a, "POST", "/v1/orders", req, idem("key-replay-1"))
	if first.Status != 201 {
		t.Fatalf("%d %s", first.Status, first.Body)
	}
	// The market moves, the first order must still be answered as it was.
	time.Sleep(5 * time.Millisecond)
	h.rate(Gold, 9_999_999)

	for i := 0; i < 3; i++ {
		again := h.call(a, "POST", "/v1/orders", req, idem("key-replay-1"))
		if again.Status != 200 || again.Header.Get("Idempotent-Replay") != "true" {
			t.Fatalf("replay %d: %d %s", i, again.Status, again.Body)
		}
		if string(again.Body) != string(first.Body) {
			t.Fatalf("replay differs:\n%s\n%s", first.Body, again.Body)
		}
	}
	if n := h.count("vendor_purchases", "true"); n != 1 {
		t.Fatalf("replay created rows: %d", n)
	}
	// A new key is a new order at the new rate.
	o := order(t, h.call(a, "POST", "/v1/orders", req, idem("key-replay-2")))
	if o.RatePaiseG != 9_999_999 {
		t.Fatalf("%+v", o)
	}
}

func TestIdempotencyKeyReuseWithDifferentRequestIsRefused(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	h.rate(Gold, 7_500_000)
	h.rate(Silver, 90_000)
	base := OrderRequest{Metal: Gold, QuantityMg: 1000, Reference: "r"}
	if r := h.call(a, "POST", "/v1/orders", base, idem("key-reuse-1")); r.Status != 201 {
		t.Fatal(r.Status)
	}
	for name, req := range map[string]OrderRequest{
		"quantity":  {Metal: Gold, QuantityMg: 1001, Reference: "r"},
		"metal":     {Metal: Silver, QuantityMg: 1000, Reference: "r"},
		"reference": {Metal: Gold, QuantityMg: 1000, Reference: "other"},
	} {
		r := h.call(a, "POST", "/v1/orders", req, idem("key-reuse-1"))
		if r.Status != 422 || r.code(t) != "idempotency_key_reuse" {
			t.Errorf("%s: %d %s", name, r.Status, r.Body)
		}
	}
	if n := h.count("vendor_purchases", "true"); n != 1 {
		t.Fatalf("rows %d", n)
	}
}

func TestConcurrentOrdersWithOneKeyMakeOneOrder(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	h.rate(Gold, 7_500_000)
	const n = 24
	var wg sync.WaitGroup
	results := make([]resp, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Only collect here. t.Fatal must not be called from a goroutine, so decoding happens below.
			results[i], errs[i] = h.tryCall(a, time.Now(), "POST", "/v1/orders", OrderRequest{Metal: Gold, QuantityMg: 700}, idem("key-race-0001"))
		}()
	}
	wg.Wait()
	ids := make([]string, n)
	statuses := make([]int, n)
	for i, r := range results {
		if errs[i] != nil {
			t.Fatalf("request %d: %v", i, errs[i])
		}
		statuses[i] = r.Status
		ids[i] = order(t, r).UUID
	}
	created := 0
	for i := range ids {
		if ids[i] == "" || ids[i] != ids[0] {
			t.Fatalf("different orders for one key: %v", ids)
		}
		switch statuses[i] {
		case 201:
			created++
		case 200:
		default:
			t.Fatalf("status %d", statuses[i])
		}
	}
	if created != 1 || h.count("vendor_purchases", "true") != 1 {
		t.Fatalf("created %d, rows %d", created, h.count("vendor_purchases", "true"))
	}
}

func TestSameKeyInTwoTenantsIsTwoOrders(t *testing.T) {
	h := newHarness(t)
	a, b := h.tenant("A", "active"), h.tenant("B", "active")
	h.rate(Gold, 7_500_000)
	req := OrderRequest{Metal: Gold, QuantityMg: 100}
	ra := h.call(a, "POST", "/v1/orders", req, idem("shared-key-1"))
	rb := h.call(b, "POST", "/v1/orders", req, idem("shared-key-1"))
	if ra.Status != 201 || rb.Status != 201 || order(t, ra).UUID == order(t, rb).UUID {
		t.Fatalf("%d %d", ra.Status, rb.Status)
	}
}

func TestOrderValidation(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	h.rate(Gold, 7_500_000)
	cases := []struct {
		name string
		body any
		hdr  map[string]string
		want int
		code string
	}{
		{"no idempotency key", OrderRequest{Metal: Gold, QuantityMg: 5}, nil, 400, "bad_idempotency_key"},
		{"short key", OrderRequest{Metal: Gold, QuantityMg: 5}, idem("abc"), 400, "bad_idempotency_key"},
		{"bad metal", OrderRequest{Metal: "tin", QuantityMg: 5}, idem("key-valid-1"), 400, "bad_metal"},
		{"zero quantity", OrderRequest{Metal: Gold}, idem("key-valid-1"), 400, "bad_quantity"},
		{"negative quantity", OrderRequest{Metal: Gold, QuantityMg: -5}, idem("key-valid-1"), 400, "bad_quantity"},
		{"huge quantity", OrderRequest{Metal: Gold, QuantityMg: MaxQuantityMg + 1}, idem("key-valid-1"), 400, "bad_quantity"},
		{"long reference", OrderRequest{Metal: Gold, QuantityMg: 5, Reference: string(make([]byte, 65))}, idem("key-valid-1"), 400, "bad_reference"},
		{"not json", []byte(`{`), idem("key-valid-1"), 400, "bad_body"},
		{"unknown field", []byte(`{"metal":"gold","quantity_mg":5,"price":1}`), idem("key-valid-1"), 400, "bad_body"},
		{"float quantity", []byte(`{"metal":"gold","quantity_mg":5.5}`), idem("key-valid-1"), 400, "bad_body"},
		{"trailing data", []byte(`{"metal":"gold","quantity_mg":5} {}`), idem("key-valid-1"), 400, "bad_body"},
		{"no rate for metal", OrderRequest{Metal: Silver, QuantityMg: 5}, idem("key-valid-1"), 503, "no_rate"},
	}
	for _, c := range cases {
		r := h.call(a, "POST", "/v1/orders", c.body, c.hdr)
		if r.Status != c.want || r.code(t) != c.code {
			t.Errorf("%s: %d %s", c.name, r.Status, r.Body)
		}
	}
	if n := h.count("vendor_purchases", "true"); n != 0 {
		t.Fatalf("rejected orders were stored: %d", n)
	}
	// Largest allowed order does not overflow.
	r := h.call(a, "POST", "/v1/orders", OrderRequest{Metal: Gold, QuantityMg: MaxQuantityMg}, idem("key-valid-big"))
	if o := order(t, r); r.Status != 201 || o.AmountPaise != MaxQuantityMg/1000*7_500_000 {
		t.Fatalf("%d %+v", r.Status, o)
	}
	// Oversized body.
	if r := h.call(a, "POST", "/v1/orders", make([]byte, maxBody+10), idem("key-valid-2")); r.Status != 413 {
		t.Fatalf("big body: %d", r.Status)
	}
}

func TestStaleRateStopsNewOrdersButNotReplays(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	old := time.Now().Add(-10 * time.Minute)
	if _, _, err := h.svc.PublishRate(context.Background(), "op", Gold, 7_500_000, &old); err != nil {
		t.Fatal(err)
	}
	r := h.call(a, "POST", "/v1/orders", OrderRequest{Metal: Gold, QuantityMg: 5}, idem("key-stale-01"))
	if r.Status != 503 || r.code(t) != "stale_rate" {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	// Fresh rate, order, then the feed goes quiet: a replay still answers.
	h.rate(Gold, 7_600_000)
	if r := h.call(a, "POST", "/v1/orders", OrderRequest{Metal: Gold, QuantityMg: 5}, idem("key-stale-02")); r.Status != 201 {
		t.Fatal(r.Status)
	}
	h.svc.RateMaxAge = time.Nanosecond
	time.Sleep(2 * time.Millisecond)
	if r := h.call(a, "POST", "/v1/orders", OrderRequest{Metal: Gold, QuantityMg: 5}, idem("key-stale-02")); r.Status != 200 {
		t.Fatalf("replay after the feed went quiet: %d", r.Status)
	}
	if r := h.call(a, "POST", "/v1/orders", OrderRequest{Metal: Gold, QuantityMg: 5}, idem("key-stale-03")); r.Status != 503 {
		t.Fatalf("new order on a stale rate: %d", r.Status)
	}
}

func TestSuspendedAndLapsedTenants(t *testing.T) {
	h := newHarness(t)
	h.rate(Gold, 7_500_000)
	s := h.tenant("S", "suspended")
	l := h.tenant("L", "lapsed")
	req := OrderRequest{Metal: Gold, QuantityMg: 5}
	if r := h.call(s, "POST", "/v1/orders", req, idem("key-susp-001")); r.Status != 403 || r.code(t) != "tenant_suspended" {
		t.Errorf("suspended order: %d %s", r.Status, r.Body)
	}
	if r := h.call(s, "GET", "/v1/rates/latest?metal=gold", nil, nil); r.Status != 403 {
		t.Errorf("suspended read: %d", r.Status)
	}
	if r := h.call(l, "POST", "/v1/orders", req, idem("key-lapsed-1")); r.Status != 403 || r.code(t) != "tenant_not_active" {
		t.Errorf("lapsed order: %d %s", r.Status, r.Body)
	}
	if r := h.call(l, "GET", "/v1/orders", nil, nil); r.Status != 200 {
		t.Errorf("lapsed tenants may read: %d", r.Status)
	}
	if n := h.count("vendor_purchases", "true"); n != 0 {
		t.Fatalf("rows %d", n)
	}
}

func TestOrderRowsCannotBeChanged(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	h.rate(Gold, 7_500_000)
	h.call(a, "POST", "/v1/orders", OrderRequest{Metal: Gold, QuantityMg: 5}, idem("key-frozen-1"))
	ctx := context.Background()
	for _, sql := range []string{
		"UPDATE vendor_purchases SET quantity_mg = 1",
		"UPDATE vendor_purchases SET amount_paise = 1",
		"UPDATE vendor_purchases SET tenant_id = tenant_id + 1",
		"DELETE FROM vendor_purchases",
		"TRUNCATE vendor_purchases",
	} {
		if _, err := h.admin.Exec(ctx, sql); err == nil {
			t.Errorf("owner could run %q", sql)
		}
		if _, err := h.app.Exec(ctx, sql); err == nil {
			t.Errorf("app role could run %q", sql)
		}
	}
	var amount int64
	_ = h.admin.QueryRow(ctx, "SELECT amount_paise FROM vendor_purchases").Scan(&amount)
	if amount != 37_500 {
		t.Fatalf("amount %d", amount)
	}
}

func TestManyOrdersKeepExactTotals(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	h.rate(Gold, 7_333_333)
	var sumMg, sumPaise int64
	for i := 1; i <= 25; i++ {
		mg := int64(i*137 + 1)
		o := order(t, h.call(a, "POST", "/v1/orders", OrderRequest{Metal: Gold, QuantityMg: mg}, idem(fmt.Sprintf("key-many-%04d", i))))
		sumMg += o.QuantityMg
		sumPaise += o.AmountPaise
		if o.AmountPaise != AmountPaise(mg, 7_333_333) {
			t.Fatalf("order %d amount %d", i, o.AmountPaise)
		}
	}
	var dbMg, dbPaise int64
	if err := h.admin.QueryRow(context.Background(), "SELECT sum(quantity_mg), sum(amount_paise) FROM vendor_purchases").Scan(&dbMg, &dbPaise); err != nil {
		t.Fatal(err)
	}
	if dbMg != sumMg || dbPaise != sumPaise {
		t.Fatalf("db %d/%d api %d/%d", dbMg, dbPaise, sumMg, sumPaise)
	}
}
