package flowtest

import (
	"testing"
	"time"
)

// GET /v1/purchases does not exist yet. The path and the "items" field are a proposal, the same shape as GET /v1/invoices.
// Each item looks like the answer of GET /v1/purchases/{uuid}.
func TestCustomerListsTheirOwnPurchases(t *testing.T) {
	w := newPurchaseWorld(t)
	e := w.e
	list := func(s Session) []map[string]any {
		t.Helper()
		r := e.Call(t, s, "GET", "/v1/purchases", "", nil)
		if r.Status != 200 {
			t.Fatalf("list: %d %v", r.Status, r.Body)
		}
		out := []map[string]any{}
		for _, it := range invItems(r) {
			out = append(out, it.(map[string]any))
		}
		return out
	}
	if got := list(w.cust); len(got) != 0 {
		t.Fatalf("a new customer has %d purchases", len(got))
	}

	// One purchase in each state a customer may come back to, a second apart.
	refunded := w.open(t)
	w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_short", refunded.Str("order_id"), purchaseAmount-1, e.Clock.Now())))
	e.Events.Settle(t)
	e.Clock.Advance(time.Second)
	paid := w.open(t)
	w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_ok", paid.Str("order_id"), purchaseAmount, e.Clock.Now())))
	e.Clock.Advance(time.Second)
	waiting := w.open(t)

	want := []struct{ uuid, state string }{ // newest first
		{waiting.Str("uuid"), "awaiting_payment"}, {paid.Str("uuid"), "paid"}, {refunded.Str("uuid"), "refunded"},
	}
	got := list(w.cust)
	if len(got) != len(want) {
		t.Fatalf("%d purchases, want %d: %v", len(got), len(want), got)
	}
	for i, x := range want {
		if got[i]["uuid"] != x.uuid || got[i]["state"] != x.state {
			t.Errorf("item %d is %v %v, want %s %s", i, got[i]["uuid"], got[i]["state"], x.uuid, x.state)
		}
		if got[i]["metal"] != "gold" || got[i]["amount_paise"] != float64(purchaseAmount) {
			t.Errorf("item %d: %v", i, got[i])
		}
	}

	// Another customer of the shop, and the same phone number at another shop, see nothing of it.
	if n := len(list(e.Customer(t, e.A, "9876540002"))); n != 0 {
		t.Errorf("another customer sees %d", n)
	}
	if n := len(list(e.Customer(t, e.B, "9876540001"))); n != 0 {
		t.Errorf("another shop sees %d", n)
	}
	if r := e.CallTenant(t, e.A, "", "GET", "/v1/purchases", "", nil); r.Status != 401 {
		t.Errorf("without sign in: %d", r.Status)
	}
	if r := e.Call(t, e.Staff(t, e.A, "s@a.test", "counter_staff"), "GET", "/v1/purchases", "", nil); r.Status != 403 {
		t.Errorf("staff on the customer route: %d", r.Status)
	}
}
