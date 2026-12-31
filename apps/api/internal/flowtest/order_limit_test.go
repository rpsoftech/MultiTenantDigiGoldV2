package flowtest

import (
	"context"
	"testing"
)

// The vendor takes at most 100 kg in one order. On dynamic pricing a larger sale could never be covered, so it is refused
// before the customer pays. A shop with a fixed price buys nothing from the vendor and has no such limit.
func TestSaleAboveTheVendorOrderLimitIsRefused(t *testing.T) {
	const kg100 = int64(60_000_000_000) // paise, at Rs 6,000 a gram
	w := newPurchaseWorld(t)
	if _, err := w.e.DB.Admin.Exec(context.Background(), `UPDATE pricing_settings SET max_txn_paise_full_kyc = 0 WHERE tenant_id = $1`, w.e.A.ID); err != nil {
		t.Fatal(err) // 0: the shop set no limit of its own
	}
	buy := func(paise int64) Resp {
		return w.e.Call(t, w.cust, "POST", "/v1/purchases", Key("buy"),
			map[string]any{"metal": "silver", "amount_paise": paise, "displayed_rate_paise_g": RatePaiseG})
	}
	if r := buy(kg100); r.Status != 201 || r.Int("quantity_mg") != 100_000_000 {
		t.Fatalf("exactly 100 kg: %d %v", r.Status, r.Body)
	}
	if r := buy(kg100 + 600_000); r.Status != 422 || r.ErrCode() != "over_order_limit" {
		t.Errorf("one gram above: %d %v", r.Status, r.Body)
	}
	if _, err := w.e.DB.Admin.Exec(context.Background(),
		`UPDATE pricing_settings SET price_mode = 'fixed', fixed_rate_paise_g = 600000 WHERE tenant_id = $1`, w.e.A.ID); err != nil {
		t.Fatal(err)
	}
	if r := buy(kg100 + 600_000); r.Status != 201 {
		t.Errorf("fixed price: %d %v", r.Status, r.Body)
	}
}
