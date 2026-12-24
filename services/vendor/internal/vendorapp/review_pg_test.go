package vendorapp

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

// claim settles an order by hand, the way a statement does, so a test can place the order through the API
// (which stamps today) and still see it settled.
func (h *harness) claim(f tenantFx, orderUUID string) string {
	h.t.Helper()
	ctx := context.Background()
	var sid int64
	var suuid string
	if err := h.admin.QueryRow(ctx, `INSERT INTO vendor_settlements (tenant_id, period_start, period_end, order_count, total_amount_paise)
		VALUES ($1, '2020-01-01', '2020-01-02', 1, 0) RETURNING id, uuid::text`, f.ID).Scan(&sid, &suuid); err != nil {
		h.t.Fatal(err)
	}
	if _, err := h.admin.Exec(ctx, "UPDATE vendor_purchases SET settlement_id = $1 WHERE uuid::text = $2", sid, orderUUID); err != nil {
		h.t.Fatal(err)
	}
	return suuid
}

// Finding 1: a replay must show the same settlement as every other read of the order.
func TestReplayOfASettledOrderShowsItsSettlement(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	h.rate(Gold, 7_500_000)
	req := OrderRequest{Metal: Gold, QuantityMg: 100}
	first := order(t, h.call(a, "POST", "/v1/orders", req, idem("key-settled-1")))
	if first.SettlementID != nil {
		t.Fatalf("new order already settled: %v", *first.SettlementID)
	}
	sid := h.claim(a, first.UUID)

	replay := order(t, h.call(a, "POST", "/v1/orders", req, idem("key-settled-1")))
	got := order(t, h.call(a, "GET", "/v1/orders/"+first.UUID, nil, nil))
	var list struct{ Orders []Order }
	h.call(a, "GET", "/v1/orders", nil, nil).json(t, &list)
	for name, o := range map[string]Order{"replay": replay, "get": got, "list": list.Orders[0]} {
		if o.SettlementID == nil || *o.SettlementID != sid {
			t.Errorf("%s: settlement_id %v, want %s", name, o.SettlementID, sid)
		}
	}
	if replay.UUID != first.UUID || replay.AmountPaise != first.AmountPaise {
		t.Errorf("replay changed the order: %+v vs %+v", replay, first)
	}
}

// Finding 2: lines is a JSON array in every statement response, never null.
func TestSettlementLinesAreNeverNull(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a := h.tenant("A", "active")
	h.seedPurchase(a, day(-4), Gold, 1000, 7_500_000)
	if _, _, err := h.svc.GenerateSettlement(ctx, "op", a.ID, day(-5), day(-2)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.svc.GenerateSettlement(ctx, "op", a.ID, day(-30), day(-20)); err != nil { // no orders
		t.Fatal(err)
	}
	list := h.call(a, "GET", "/v1/settlements", nil, nil)
	if list.Status != 200 || strings.Contains(string(list.Body), `"lines":null`) || strings.Count(string(list.Body), `"lines":[`) != 2 {
		t.Fatalf("list: %s", list.Body)
	}
	var parsed struct {
		Settlements []map[string]json.RawMessage
	}
	list.json(t, &parsed)
	for _, s := range parsed.Settlements {
		if string(s["lines"]) == "null" || len(s["lines"]) == 0 || s["lines"][0] != '[' {
			t.Errorf("lines is %s", s["lines"])
		}
	}
	empty, _ := h.svc.ListSettlements(ctx, a.ID, 10)
	for _, s := range empty {
		if s.Lines == nil {
			t.Error("service returned nil lines")
		}
	}
	op := h.opCall("GET", "/operator/api/tenants/"+h.tenantUUID(a)+"/settlements", nil, nil)
	if strings.Contains(string(op.Body), `"lines":null`) {
		t.Errorf("operator: %s", op.Body)
	}
}

func (h *harness) tenantUUID(f tenantFx) string { return f.UUID }

// Finding 3: exactly one JSON value, nothing after it.
func TestDecodeStrictRejectsTrailingData(t *testing.T) {
	var v OrderRequest
	ok := `{"metal":"gold","quantity_mg":5}`
	if err := decodeStrict([]byte(ok), &v); err != nil || v.QuantityMg != 5 {
		t.Fatalf("%v %+v", err, v)
	}
	if err := decodeStrict([]byte(" "+ok+" \n"), &v); err != nil {
		t.Fatalf("surrounding whitespace is fine: %v", err)
	}
	for _, bad := range []string{ok + "{}", ok + ok, ok + " {}", ok + " 5", ok + " ]", ok + " }", ok + "x", "{}{}", "", "[]"} {
		if err := decodeStrict([]byte(bad), &v); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestOrdersRejectTrailingData(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	h.rate(Gold, 7_500_000)
	ok := `{"metal":"gold","quantity_mg":5}`
	for i, body := range []string{ok + "{}", ok + ok, ok + " ]", ok + " }", ok + " 7"} {
		r := h.call(a, "POST", "/v1/orders", []byte(body), idem("key-trail-000"+string(rune('1'+i))))
		if r.Status != 400 || r.code(t) != "bad_body" {
			t.Errorf("%q: %d %s", body, r.Status, r.Body)
		}
	}
	if h.count("vendor_purchases", "true") != 0 {
		t.Fatal("an order was created from a body with trailing data")
	}
}

func TestOperatorRejectsTrailingData(t *testing.T) {
	h := newHarness(t)
	for _, body := range []string{`{"metal":"gold","rate_paise_g":5}{}`, `{"metal":"gold","rate_paise_g":5} ]`} {
		req := mustReq("POST", h.url+"/operator/api/rates")
		req.Body = nopBody(body)
		req.SetBasicAuth("operator", opPassword)
		req.Header.Set("X-Operator-Request", "1")
		if r := do(t, req); r.Status != 400 {
			t.Errorf("%q: %d", body, r.Status)
		}
	}
	if h.count("vendor_rates", "true") != 0 {
		t.Fatal("a rate was stored")
	}
}

// Finding 4: the day bounds are IST midnights, and the claim query can use the index on (tenant_id, created_at).
func TestSettlementDayBoundsAreIndiaMidnights(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a := h.tenant("A", "active")
	at := func(date, clock string) { h.seedPurchaseAt(a, date+" "+clock+"+05:30", 1000) }
	at(day(-6), "23:59:59.999999") // last instant before the period
	at(day(-5), "00:00:00")        // first instant of the period
	at(day(-3), "23:59:59.999999") // last instant of the last day
	at(day(-2), "00:00:00")        // end is exclusive
	st, _, err := h.svc.GenerateSettlement(ctx, "op", a.ID, day(-5), day(-2))
	if err != nil || st.OrderCount != 2 {
		t.Fatalf("%+v %v", st, err)
	}
	// The unclaimed ones are the two just outside.
	if n := h.count("vendor_purchases", "settlement_id IS NULL"); n != 2 {
		t.Fatalf("unclaimed %d", n)
	}
	// The next day's statement takes the order at 00:00 and not the earlier one.
	next, _, err := h.svc.GenerateSettlement(ctx, "op", a.ID, day(-2), day(-1))
	if err != nil || next.OrderCount != 1 {
		t.Fatalf("%+v %v", next, err)
	}
}

func TestSettlementQueriesUseTheIndex(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a := h.tenant("A", "active")
	h.seedPurchase(a, day(-4), Gold, 1000, 7_500_000)
	tx, err := h.admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback(ctx)
	// Tiny table: force the planner to show what it can use, not what is cheapest for one row.
	if _, err := tx.Exec(ctx, "SET LOCAL enable_seqscan = off"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"ClaimPurchases", "InsertSettlement"} {
		args := []any{a.ID, day(-5), day(-2)}
		sql := sqlText(name)
		if name == "ClaimPurchases" {
			args = []any{a.ID, int64(1), day(-5), day(-2)}
		}
		rows, err := tx.Query(ctx, "EXPLAIN "+sql, args...)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var plan strings.Builder
		for rows.Next() {
			var line string
			_ = rows.Scan(&line)
			plan.WriteString(line + "\n")
		}
		rows.Close()
		// Using the index is not enough: the date range itself must be an index condition, or the index is
		// scanned in full and filtered row by row.
		if !strings.Contains(plan.String(), "vendor_purchases_unsettled") || !regexp.MustCompile(`Index Cond:.*created_at >=`).MatchString(plan.String()) {
			t.Errorf("%s does not range scan the unsettled index on created_at:\n%s", name, plan.String())
		}
	}
}

// Finding 5: the operator list costs the same number of transactions for one statement or many.
func TestOperatorStatementListIsNotNPlusOne(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a := h.tenant("A", "active")
	cost := func() int64 {
		before := h.app.Stat().AcquireCount()
		r := h.opCall("GET", "/operator/api/tenants/"+a.UUID+"/settlements", nil, nil)
		if r.Status != 200 {
			t.Fatalf("%d %s", r.Status, r.Body)
		}
		return h.app.Stat().AcquireCount() - before
	}
	h.seedPurchase(a, day(-20), Gold, 1000, 7_500_000)
	if _, _, err := h.svc.GenerateSettlement(ctx, "op", a.ID, day(-21), day(-19)); err != nil {
		t.Fatal(err)
	}
	one := cost()
	for i := 1; i <= 5; i++ {
		h.seedPurchase(a, day(-10-i), Gold, int64(100*i), 7_500_000)
		h.seedPurchase(a, day(-10-i), Silver, int64(7*i), 90_000)
		if _, _, err := h.svc.GenerateSettlement(ctx, "op", a.ID, day(-10-i), day(-9-i)); err != nil {
			t.Fatal(err)
		}
	}
	if many := cost(); many != one {
		t.Fatalf("1 statement cost %d acquires, 6 cost %d", one, many)
	}
}

func TestOperatorStatementLinesLandOnTheRightStatement(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a := h.tenant("A", "active")
	want := map[string][]SettlementLine{}
	for i := 1; i <= 4; i++ {
		d := day(-10 - i)
		h.seedPurchase(a, d, Gold, int64(100*i), 7_500_000)
		lines := []SettlementLine{{Metal: Gold, OrderCount: 1, QuantityMg: int64(100 * i), AmountPaise: AmountPaise(int64(100*i), 7_500_000)}}
		if i%2 == 0 { // some statements have two metals, some one
			h.seedPurchase(a, d, Silver, int64(9*i), 90_000)
			lines = append(lines, SettlementLine{Metal: Silver, OrderCount: 1, QuantityMg: int64(9 * i), AmountPaise: AmountPaise(int64(9*i), 90_000)})
		}
		st, _, err := h.svc.GenerateSettlement(ctx, "op", a.ID, d, day(-9-i))
		if err != nil {
			t.Fatal(err)
		}
		want[st.UUID] = lines
	}
	got, err := h.svc.ListSettlementsWithLines(ctx, a.ID, 100)
	if err != nil || len(got) != 4 {
		t.Fatalf("%v %d", err, len(got))
	}
	for _, s := range got {
		w := want[s.UUID]
		if len(s.Lines) != len(w) {
			t.Fatalf("%s: %d lines, want %d", s.UUID, len(s.Lines), len(w))
		}
		for i := range w {
			if s.Lines[i] != w[i] {
				t.Errorf("%s line %d: %+v want %+v", s.UUID, i, s.Lines[i], w[i])
			}
		}
	}
	if none, err := h.svc.ListSettlementsWithLines(ctx, a.ID+999, 10); err != nil || len(none) != 0 || none == nil {
		t.Fatalf("other tenant: %v %v", none, err)
	}
}

// Finding 6: a cancelled or expired request is a 503 on both surfaces, never a 500.
func TestCancelledRequestsAre503(t *testing.T) {
	for name, err := range map[string]error{
		"canceled": context.Canceled, "deadline": context.DeadlineExceeded,
		"wrapped": errors.Join(errors.New("db"), context.Canceled),
	} {
		app := fiber.New()
		app.Get("/x", func(c fiber.Ctx) error { return failResponse(c, nil, err) })
		res, e := app.Test(mustReq("GET", "/x"))
		if e != nil || res.StatusCode != 503 {
			t.Errorf("%s: %v %v", name, res, e)
		}
	}
	app := fiber.New()
	app.Get("/x", func(c fiber.Ctx) error { return failResponse(c, nil, errors.New("boom")) })
	if res, _ := app.Test(mustReq("GET", "/x")); res.StatusCode != 500 {
		t.Errorf("plain errors stay 500: %d", res.StatusCode)
	}
}

func TestOperatorMapsCancelledWorkTo503(t *testing.T) {
	h := newHarness(t)
	h.tenant("A", "active")
	// A service whose rate lookup is cancelled: the operator routes must answer 503 like the signed API.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	app := fiber.New()
	op := &Operator{Svc: h.svc, User: "operator", Password: opPassword}
	app.Use(func(c fiber.Ctx) error { c.SetContext(ctx); return c.Next() })
	op.Register(app)
	req := mustReq("GET", "/operator/api/rates")
	req.SetBasicAuth("operator", opPassword)
	res, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil || res.StatusCode != 503 {
		t.Fatalf("%v %v", res, err)
	}
	_ = time.Second
}

// Finding 7: every operation that reads a JSON body documents the 400 it can answer.
func TestSpecDocumentsBadBodyResponses(t *testing.T) {
	ops := specOperations(t)
	skip := map[string]bool{"POST /operator/api/tenants/{t}/clients/{c}/revoke": true} // body ignored
	checked := 0
	for name, op := range ops {
		if !op.hasRequestBody || skip[name] {
			continue
		}
		checked++
		if !op.has400 {
			t.Errorf("%s reads a body but documents no 400", name)
		}
	}
	if checked < 4 {
		t.Fatalf("only %d operations with a body found: the scan is broken", checked)
	}
}
