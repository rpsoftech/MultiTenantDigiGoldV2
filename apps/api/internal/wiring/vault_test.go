package wiring_test

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
)

// The routes must exist on the api the production wiring builds, not only where a test sets the dependencies itself.
func TestWiredVaultRoutes(t *testing.T) {
	for _, c := range []struct {
		provider string
		create   int
	}{{"", http.StatusUnprocessableEntity}, {"fake", http.StatusCreated}} {
		t.Run("provider="+c.provider, func(t *testing.T) {
			var deps server.Deps
			s := newQuoteShopWith(t, func(e *env) { e.cfg.SIPProvider = c.provider }, func(d *server.Deps) { deps = *d })
			if deps.Wallet == nil || deps.Plans == nil {
				t.Fatal("wallet or SIP not wired")
			}
			cust := s.customer(t, s.a, "9876500009")
			for _, path := range []string{"/v1/wallet/balance", "/v1/wallet/passbook", "/v1/sips"} {
				if r := s.call(t, s.a.Domain, cust, http.MethodGet, path, "", nil); r.status != http.StatusOK {
					t.Errorf("%s: %d %v", path, r.status, r.body)
				}
			}
			// The web app asks by domain, the mobile app by the shop's uuid: both learn whether to show SIPs.
			for _, path := range []string{"/v1/page-config", "/v1/tenants/" + s.a.UUID + "/page-config"} {
				r := s.call(t, s.a.Domain, "", http.MethodGet, path, "", nil)
				if r.status != http.StatusOK || r.body["sip_enabled"] != (c.provider != "") {
					t.Errorf("%s: %d sip_enabled=%v", path, r.status, r.body["sip_enabled"])
				}
			}
			r := s.call(t, s.a.Domain, cust, http.MethodPost, "/v1/sips", "wired-sip-0000000001", map[string]any{"metal": "gold", "amount_paise": 50_000})
			if r.status != c.create {
				t.Errorf("create: %d %v, want %d", r.status, r.body, c.create)
			}
			if c.provider == "" && !strings.Contains(fmt.Sprint(r.body), "sip_not_available") {
				t.Errorf("create without a provider: %v, want the code sip_not_available", r.body)
			}
		})
	}
}
