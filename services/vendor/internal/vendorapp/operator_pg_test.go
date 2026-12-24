package vendorapp

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

func (h *harness) opCall(method, path string, body any, mut func(*http.Request)) resp {
	h.t.Helper()
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	req, _ := http.NewRequest(method, h.url+path, bytes.NewReader(raw))
	req.SetBasicAuth("operator", opPassword)
	req.Header.Set("Content-Type", "application/json")
	if method != "GET" {
		req.Header.Set("X-Operator-Request", "1")
	}
	if mut != nil {
		mut(req)
	}
	return do(h.t, req)
}

func TestOperatorNeedsLogin(t *testing.T) {
	h := newHarness(t)
	for _, c := range []struct {
		name string
		mut  func(*http.Request)
	}{
		{"none", func(r *http.Request) { r.Header.Del("Authorization") }},
		{"wrong password", func(r *http.Request) { r.SetBasicAuth("operator", "wrong-password-123") }},
		{"wrong user", func(r *http.Request) { r.SetBasicAuth("root", opPassword) }},
		{"empty", func(r *http.Request) { r.SetBasicAuth("", "") }},
		{"password prefix", func(r *http.Request) { r.SetBasicAuth("operator", opPassword[:5]) }},
	} {
		for _, p := range []string{"/operator", "/operator/api/tenants", "/operator/api/rates"} {
			r := h.opCall("GET", p, nil, c.mut)
			if r.Status != 401 || r.Header.Get("WWW-Authenticate") == "" {
				t.Errorf("%s %s: %d", c.name, p, r.Status)
			}
		}
	}
	// A server with no password configured refuses everyone, even an empty guess.
	off := NewApp(&API{Svc: h.svc, Window: time.Minute}, &Operator{Svc: h.svc, User: "operator"}, nil)
	req := mustReq("GET", "/operator/api/tenants")
	req.SetBasicAuth("operator", "")
	res, err := off.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil || res.StatusCode != 401 {
		t.Fatalf("empty configured password: %v %v", res, err)
	}
}

func TestOperatorChangesNeedTheGuardHeader(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	noHeader := func(r *http.Request) { r.Header.Del("X-Operator-Request") }
	for _, p := range []struct{ path string }{
		{"/operator/api/rates"},
		{"/operator/api/tenants/" + a.UUID + "/clients"},
		{"/operator/api/tenants/" + a.UUID + "/settlements"},
		{"/operator/api/tenants/" + a.UUID + "/clients/" + mustClientUUID(t, h, a) + "/revoke"},
	} {
		if r := h.opCall("POST", p.path, map[string]any{}, noHeader); r.Status != 403 {
			t.Errorf("%s: %d", p.path, r.Status)
		}
	}
	if n := h.count("vendor_rates", "true") + h.count("vendor_audit", "action <> 'client.create'"); n != 0 {
		t.Fatalf("a refused change had effect: %d", n)
	}
	if r := h.opCall("GET", "/operator/api/tenants", nil, noHeader); r.Status != 200 {
		t.Fatalf("reads need no header: %d", r.Status)
	}
}

func TestOperatorPanelPage(t *testing.T) {
	h := newHarness(t)
	r := h.opCall("GET", "/operator", nil, nil)
	if r.Status != 200 || !strings.Contains(string(r.Body), "Vendor operator") ||
		!strings.Contains(r.Header.Get("Content-Security-Policy"), "default-src 'none'") ||
		!strings.Contains(r.Header.Get("Content-Type"), "text/html") || r.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v", r.Status, r.Header)
	}
}

func TestOperatorEndToEnd(t *testing.T) {
	h := newHarness(t)
	f := &fakeFwd{}
	h.svc.Forwarder = f
	t1 := h.tenant("Shop A", "active")
	h.tenant("Shop B", "suspended")

	var tl struct{ Tenants []Tenant }
	h.opCall("GET", "/operator/api/tenants", nil, nil).json(t, &tl)
	if len(tl.Tenants) != 2 || tl.Tenants[0].Name != "Shop A" {
		t.Fatalf("%+v", tl)
	}

	// Publish a rate and see it in the history and forwarded.
	r := h.opCall("POST", "/operator/api/rates", map[string]any{"metal": "gold", "rate_paise_g": 7_500_000}, nil)
	var pub struct {
		Rate      Rate
		Forwarded bool
	}
	r.json(t, &pub)
	if r.Status != 201 || pub.Rate.RatePaiseG != 7_500_000 || pub.Rate.PublishedBy != "operator" || !pub.Forwarded || len(f.got) != 1 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	var hist map[string][]Rate
	h.opCall("GET", "/operator/api/rates", nil, nil).json(t, &hist)
	if len(hist["gold"]) != 1 || len(hist["silver"]) != 0 {
		t.Fatalf("%+v", hist)
	}
	for _, bad := range []map[string]any{
		{"metal": "tin", "rate_paise_g": 5}, {"metal": "gold", "rate_paise_g": 0}, {"metal": "gold", "rate_paise_g": 1.5},
		{"metal": "gold", "rate_paise_g": 5, "extra": 1}, {"metal": "gold", "rate_paise_g": 5, "as_of": "2999-01-01T00:00:00Z"},
	} {
		if r := h.opCall("POST", "/operator/api/rates", bad, nil); r.Status != 400 {
			t.Errorf("%v: %d %s", bad, r.Status, r.Body)
		}
	}
	// A forwarding failure is reported, the rate is kept.
	f.err = http.ErrServerClosed
	r = h.opCall("POST", "/operator/api/rates", map[string]any{"metal": "gold", "rate_paise_g": 7_510_000}, nil)
	var pub2 map[string]any
	r.json(t, &pub2)
	if r.Status != 201 || pub2["forwarded"] != false || pub2["forward_error"] == nil {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	f.err = nil

	// Issue a credential, show the secret once, and use it for a real order.
	var nc NewClient
	r = h.opCall("POST", "/operator/api/tenants/"+t1.UUID+"/clients", map[string]string{"label": "shop server"}, nil)
	r.json(t, &nc)
	if r.Status != 201 || nc.Secret == "" || nc.KeyID == "" || nc.Label != "shop server" {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	var cl struct{ Clients []map[string]any }
	h.opCall("GET", "/operator/api/tenants/"+t1.UUID+"/clients", nil, nil).json(t, &cl)
	if len(cl.Clients) != 2 {
		t.Fatalf("%+v", cl)
	}
	for _, c := range cl.Clients {
		if _, has := c["secret"]; has {
			t.Fatal("secret listed")
		}
	}
	fresh := tenantFx{ID: t1.ID, UUID: t1.UUID, KeyID: nc.KeyID, Secret: nc.Secret}
	if r := h.call(fresh, "POST", "/v1/orders", OrderRequest{Metal: Gold, QuantityMg: 1000}, idem("key-op-0001")); r.Status != 201 {
		t.Fatalf("order with issued credential: %d %s", r.Status, r.Body)
	}
	// Revoke it.
	if r := h.opCall("POST", "/operator/api/tenants/"+t1.UUID+"/clients/"+nc.UUID+"/revoke", map[string]any{}, nil); r.Status != 200 {
		t.Fatalf("revoke %d %s", r.Status, r.Body)
	}
	if r := h.call(fresh, "GET", "/v1/orders", nil, nil); r.Status != 401 {
		t.Fatalf("revoked: %d", r.Status)
	}

	// Orders listing.
	var ol struct{ Orders []Order }
	h.opCall("GET", "/operator/api/tenants/"+t1.UUID+"/orders", nil, nil).json(t, &ol)
	if len(ol.Orders) != 1 || ol.Orders[0].AmountPaise != 7_510_000 {
		t.Fatalf("%+v", ol)
	}

	// Settlement: seeded history, operator generates it, asks twice.
	h.seedPurchase(t1, day(-4), Gold, 2000, 7_500_000)
	body := map[string]string{"period_start": day(-5), "period_end": day(-2)}
	r = h.opCall("POST", "/operator/api/tenants/"+t1.UUID+"/settlements", body, nil)
	var st Settlement
	r.json(t, &st)
	if r.Status != 201 || st.OrderCount != 1 || st.TotalAmountPaise != 15_000_000 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	if r := h.opCall("POST", "/operator/api/tenants/"+t1.UUID+"/settlements", body, nil); r.Status != 200 {
		t.Fatalf("second ask: %d", r.Status)
	}
	var sl struct{ Settlements []Settlement }
	h.opCall("GET", "/operator/api/tenants/"+t1.UUID+"/settlements", nil, nil).json(t, &sl)
	if len(sl.Settlements) != 1 || len(sl.Settlements[0].Lines) != 1 {
		t.Fatalf("%+v", sl)
	}
	if r := h.opCall("POST", "/operator/api/tenants/"+t1.UUID+"/settlements", map[string]string{"period_start": "x", "period_end": "y"}, nil); r.Status != 400 {
		t.Fatalf("bad period: %d", r.Status)
	}

	// Unknown tenants.
	for _, id := range []string{"00000000-0000-0000-0000-000000000000", "nope"} {
		if r := h.opCall("GET", "/operator/api/tenants/"+id+"/orders", nil, nil); r.Status != 404 {
			t.Errorf("%s: %d", id, r.Status)
		}
	}
	if r := h.opCall("POST", "/operator/api/tenants/"+t1.UUID+"/clients/nope/revoke", map[string]any{}, nil); r.Status != 404 {
		t.Errorf("unknown client: %d", r.Status)
	}
	if r := h.opCall("POST", "/operator/api/tenants/"+t1.UUID+"/clients", nil, func(r *http.Request) { r.Body = http.NoBody }); r.Status != 400 {
		t.Errorf("empty body: %d", r.Status)
	}

	// Everything an operator changed is in the audit trail, and it never holds a secret.
	for _, action := range []string{"rate.publish", "client.create", "client.revoke", "settlement.generate"} {
		if h.count("vendor_audit", "action = $1 AND actor = 'operator'", action) == 0 {
			t.Errorf("no audit row for %s", action)
		}
	}
	if h.count("vendor_audit", "detail::text LIKE '%' || $1 || '%'", nc.Secret) != 0 {
		t.Error("secret written to the audit trail")
	}
}
