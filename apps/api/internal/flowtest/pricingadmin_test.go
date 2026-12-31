package flowtest_test

import (
	"context"
	"net/http"
	"sync"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
)

const pricingAdmin = "/v1/admin/pricing"

// settings is a valid dynamic save made from base (nil for a metal with no settings).
func settings(base any, change map[string]any) map[string]any {
	body := map[string]any{"base_updated_at": base, "mode": "dynamic", "fixed_rate_paise_g": 0,
		"margin_type": "percent", "margin_value": 200, "gst_enabled": true, "gst_bps": 300, "weekend_trading": true}
	for k, v := range change {
		body[k] = v
	}
	return body
}

// noPricing removes the rows the harness seeds, so the tenant is a new shop.
func noPricing(t *testing.T, e *flowtest.Env) {
	t.Helper()
	if _, err := e.DB.Admin.Exec(context.Background(), "DELETE FROM pricing_settings"); err != nil {
		t.Fatal(err)
	}
}

func metalItem(t *testing.T, r flowtest.Resp, metal string) map[string]any {
	t.Helper()
	items, _ := r.Body["items"].([]any)
	for _, it := range items {
		if m := it.(map[string]any); m["metal"] == metal {
			return m
		}
	}
	return nil
}

func TestPricingSettingsNewShopCanShowPrices(t *testing.T) {
	e := flowtest.New(t)
	noPricing(t, e)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)

	if r := e.Call(t, owner, http.MethodGet, pricingAdmin, "", nil); r.Status != 200 || len(r.Body["items"].([]any)) != 0 {
		t.Fatalf("new shop: %d %v", r.Status, r.Body)
	}
	r := e.Call(t, owner, http.MethodPut, pricingAdmin+"/gold", "", settings(nil, nil))
	if r.Status != 200 || r.Str("metal") != "gold" || r.Str("updated_at") == "" {
		t.Fatalf("save: %d %v", r.Status, r.Body)
	}
	rates := e.CallTenant(t, e.A, "", http.MethodGet, "/v1/rates", "", nil)
	list, _ := rates.Body["rates"].([]any)
	if rates.Status != 200 || len(list) != 1 {
		t.Fatalf("rates: %d %v", rates.Status, rates.Body)
	}
	// Rs 6,000 vendor rate, 2% margin, 3% GST.
	got := list[0].(map[string]any)
	if got["available"] != true || got["final_rate_paise_g"] != float64(630_360) {
		t.Fatalf("price: %v", got)
	}

	// Fixed pricing replaces it, and keeps the limits the screen does not set.
	r = e.Call(t, owner, http.MethodPut, pricingAdmin+"/gold", "", settings(r.Str("updated_at"), map[string]any{
		"mode": "fixed", "fixed_rate_paise_g": 700_000, "margin_type": "none", "margin_value": 0, "gst_enabled": false}))
	if r.Status != 200 || r.Int("fixed_rate_paise_g") != 700_000 {
		t.Fatalf("fixed: %d %v", r.Status, r.Body)
	}
	read := e.Call(t, owner, http.MethodGet, pricingAdmin, "", nil)
	if m := metalItem(t, read, "gold"); m == nil || m["mode"] != "fixed" || m["updated_at"] != r.Str("updated_at") {
		t.Fatalf("read back: %v", read.Body)
	}
	if n := e.Count(t, "SELECT count(*) FROM pricing_settings WHERE tenant_id = $1 AND max_txn_paise_no_kyc = 5000000", e.A.ID); n != 1 {
		t.Fatalf("limits lost: %d", n)
	}
}

func TestPricingSettingsAreAuditedAndRetrySafe(t *testing.T) {
	e := flowtest.New(t)
	noPricing(t, e)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	audits := func() int {
		return e.Count(t, "SELECT count(*) FROM audit_logs WHERE action = 'pricing_settings.save'")
	}

	first := e.Call(t, owner, http.MethodPut, pricingAdmin+"/gold", "", settings(nil, nil))
	// The same request again, as after a lost answer: success, no second row and no second audit entry.
	again := e.Call(t, owner, http.MethodPut, pricingAdmin+"/gold", "", settings(nil, nil))
	if first.Status != 200 || again.Status != 200 || again.Str("updated_at") != first.Str("updated_at") || audits() != 1 {
		t.Fatalf("retry: %v / %v, %d audits", first.Body, again.Body, audits())
	}
	second := e.Call(t, owner, http.MethodPut, pricingAdmin+"/gold", "",
		settings(first.Str("updated_at"), map[string]any{"margin_value": 250}))
	if second.Status != 200 || audits() != 2 {
		t.Fatalf("second: %v, %d audits", second.Body, audits())
	}
	// A change made from an old version, or from none, is refused and changes nothing.
	for _, base := range []any{first.Str("updated_at"), nil} {
		r := e.Call(t, owner, http.MethodPut, pricingAdmin+"/gold", "", settings(base, map[string]any{"margin_value": 900}))
		if r.Status != 409 || r.ErrCode() != "settings_changed" {
			t.Fatalf("base %v: %d %v", base, r.Status, r.Body)
		}
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs a JOIN pricing_settings p ON p.id = a.entity_id
		WHERE a.entity = 'pricing_settings' AND a.tenant_id = $1 AND a.actor_type = 'staff' AND a.actor_id IS NOT NULL
		AND a.detail->'before'->>'margin_value' = '200' AND a.detail->'after'->>'margin_value' = '250'`, e.A.ID); n != 1 {
		t.Fatalf("audit detail: %d", n)
	}
	if n := e.Count(t, "SELECT count(*) FROM pricing_settings WHERE margin_value = 250"); n != 1 {
		t.Fatalf("stored: %d", n)
	}
}

func TestPricingSettingsRefusesBadInput(t *testing.T) {
	e := flowtest.New(t)
	noPricing(t, e)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	missing := settings(nil, nil)
	delete(missing, "weekend_trading")
	noBase := settings(nil, nil)
	delete(noBase, "base_updated_at")
	for name, c := range map[string]struct {
		body map[string]any
		code string
	}{
		"missing field":      {missing, "bad_body"},
		"missing base":       {noBase, "bad_body"},
		"decimal":            {settings(nil, map[string]any{"margin_value": 2.5}), "bad_body"},
		"bad base":           {settings("yesterday", nil), "bad_body"},
		"unknown mode":       {settings(nil, map[string]any{"mode": "auto"}), "invalid_settings"},
		"unknown margin":     {settings(nil, map[string]any{"margin_type": "flat"}), "invalid_settings"},
		"negative margin":    {settings(nil, map[string]any{"margin_value": -1}), "invalid_settings"},
		"huge margin":        {settings(nil, map[string]any{"margin_value": 100_001}), "invalid_settings"},
		"gst over 100%":      {settings(nil, map[string]any{"gst_bps": 10_001}), "invalid_settings"},
		"fixed without rate": {settings(nil, map[string]any{"mode": "fixed", "margin_type": "none", "margin_value": 0}), "invalid_settings"},
		"fixed with margin":  {settings(nil, map[string]any{"mode": "fixed", "fixed_rate_paise_g": 700_000}), "invalid_settings"},
		"dynamic with rate":  {settings(nil, map[string]any{"fixed_rate_paise_g": 1}), "invalid_settings"},
		"value with none":    {settings(nil, map[string]any{"margin_type": "none"}), "invalid_settings"},
	} {
		if r := e.Call(t, owner, http.MethodPut, pricingAdmin+"/gold", "", c.body); r.Status != 400 || r.ErrCode() != c.code {
			t.Errorf("%s: %d %v", name, r.Status, r.Body)
		}
	}
	if r := e.Call(t, owner, http.MethodPut, pricingAdmin+"/platinum", "", settings(nil, nil)); r.Status != 404 {
		t.Errorf("metal: %d", r.Status)
	}
	if n := e.Count(t, "SELECT count(*) FROM pricing_settings"); n != 0 {
		t.Fatalf("refused saves stored %d rows", n)
	}
}

func TestPricingSettingsOwnerOfTheTenantOnly(t *testing.T) {
	e := flowtest.New(t)
	noPricing(t, e)
	ownerA := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	ownerB := e.Staff(t, e.B, "owner@b.test", auth.RoleOwner)
	for _, s := range []flowtest.Session{
		e.Staff(t, e.A, "counter@a.test", auth.RoleCounterStaff),
		e.Staff(t, e.A, "books@a.test", auth.RoleAccountant),
		e.Customer(t, e.A, "9000000001"),
	} {
		if r := e.Call(t, s, http.MethodGet, pricingAdmin, "", nil); r.Status != 403 {
			t.Fatalf("read: %d", r.Status)
		}
		if r := e.Call(t, s, http.MethodPut, pricingAdmin+"/gold", "", settings(nil, nil)); r.Status != 403 {
			t.Fatalf("save: %d", r.Status)
		}
	}
	if r := e.CallTenant(t, e.A, "", http.MethodPut, pricingAdmin+"/gold", "", settings(nil, nil)); r.Status != 401 {
		t.Fatalf("anonymous: %d", r.Status)
	}
	if r := e.Call(t, ownerA, http.MethodPut, pricingAdmin+"/gold", "", settings(nil, nil)); r.Status != 200 {
		t.Fatalf("save: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, ownerB, http.MethodGet, pricingAdmin, "", nil); r.Status != 200 || len(r.Body["items"].([]any)) != 0 {
		t.Fatalf("tenant B sees tenant A: %v", r.Body)
	}
	if r := e.CallTenant(t, e.B, ownerA.Token, http.MethodPut, pricingAdmin+"/gold", "", settings(nil, nil)); r.Status != 401 {
		t.Fatalf("cross tenant token: %d", r.Status)
	}
}

// Changes made at the same moment from nothing: exactly one wins.
func TestPricingSettingsConcurrentSaves(t *testing.T) {
	e := flowtest.New(t)
	noPricing(t, e)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	statuses := make([]int, 6)
	var wg sync.WaitGroup
	for i := range statuses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := e.TryCall(owner, http.MethodPut, pricingAdmin+"/gold", "", settings(nil, map[string]any{"margin_value": 100 + i}))
			if err != nil {
				t.Error(err)
				return
			}
			statuses[i] = r.Status
		}()
	}
	wg.Wait()
	won := 0
	for _, s := range statuses {
		switch s {
		case 200:
			won++
		case 409:
		default:
			t.Fatalf("statuses %v", statuses)
		}
	}
	if won != 1 {
		t.Fatalf("statuses %v", statuses)
	}
}
