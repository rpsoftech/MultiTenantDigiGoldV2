package vendorapp

import "testing"

// The API sends a refused order again under the same idempotency key, after someone fixed the cause. That is safe
// only if a refusal is not remembered: it stores nothing, so the key is judged again and fills at most once.
func TestARefusedOrderIsJudgedAgainUnderTheSameKey(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	h.rate(Gold, 7_500_000)
	bad := OrderRequest{Metal: Gold, QuantityMg: MaxQuantityMg + 1, Reference: "txn-1"}
	for i := 0; i < 2; i++ {
		if r := h.call(a, "POST", "/v1/orders", bad, idem("key-refused-1")); r.Status != 400 || r.code(t) != "bad_quantity" {
			t.Fatalf("refusal %d: %d %s", i, r.Status, r.Body)
		}
	}
	// No rate for this metal yet: the same request under the same key is filled once there is one.
	req := OrderRequest{Metal: Silver, QuantityMg: 500, Reference: "txn-2"}
	if r := h.call(a, "POST", "/v1/orders", req, idem("key-refused-2")); r.Status != 503 {
		t.Fatalf("no rate: %d %s", r.Status, r.Body)
	}
	if n := h.count("vendor_purchases", "true"); n != 0 {
		t.Fatalf("a refused order was stored: %d rows", n)
	}
	h.rate(Silver, 90_000)
	if r := h.call(a, "POST", "/v1/orders", req, idem("key-refused-2")); r.Status != 201 {
		t.Fatalf("after the cause is fixed: %d %s", r.Status, r.Body)
	}
	// The key of the refused request is not spent either.
	good := OrderRequest{Metal: Gold, QuantityMg: 500, Reference: "txn-1"}
	if r := h.call(a, "POST", "/v1/orders", good, idem("key-refused-1")); r.Status != 201 {
		t.Fatalf("key of a refused order: %d %s", r.Status, r.Body)
	}
	for _, x := range []struct {
		req OrderRequest
		key string
	}{{req, "key-refused-2"}, {good, "key-refused-1"}} {
		if r := h.call(a, "POST", "/v1/orders", x.req, idem(x.key)); r.Status != 200 {
			t.Fatalf("replay: %d %s", r.Status, r.Body)
		}
	}
	if n := h.count("vendor_purchases", "true"); n != 2 {
		t.Fatalf("%d rows, want one per filled key", n)
	}
}
