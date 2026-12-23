package flowtest_test

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

func byTenant(uuid string) string { return "/v1/tenants/" + uuid + "/page-config" }

// The app knows its tenant by uuid and calls a host that need not be any shop's domain.
func TestPageConfigByTenantUUID(t *testing.T) {
	e := flowtest.New(t)
	app := testutil.Tenant{UUID: e.A.UUID} // the zero domain: no tenant owns the host of this request
	get := func(uuid string) flowtest.Resp {
		return e.CallTenant(t, app, "", http.MethodGet, byTenant(uuid), "", nil)
	}
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	if r := e.Call(t, owner, http.MethodPut, pageAdmin, "", save("First", 0)); r.Status != 200 {
		t.Fatalf("save: %d %v", r.Status, r.Body)
	}

	if r := get(strings.ToUpper(e.A.UUID)); r.Status != 200 || r.Str("tenant_id") != e.A.UUID || r.Int("version") != 1 || brandOf(t, r) != "First" {
		t.Fatalf("tenant A: %d %v", r.Status, r.Body)
	}
	// Tenant B saved nothing: its own default, never A's saved pages, whatever domain asks.
	for _, host := range []testutil.Tenant{app, e.A, e.B} {
		r := e.CallTenant(t, host, "", http.MethodGet, byTenant(e.B.UUID), "", nil)
		if r.Status != 200 || r.Str("tenant_id") != e.B.UUID || r.Int("version") != 0 || brandOf(t, r) != "Shop B" {
			t.Fatalf("tenant B on %q: %d %v", host.Domain, r.Status, r.Body)
		}
	}
}

func TestPageConfigByTenantUUIDStatus(t *testing.T) {
	e := flowtest.New(t)
	get := func(uuid string) flowtest.Resp {
		return e.CallTenant(t, testutil.Tenant{}, "", http.MethodGet, byTenant(uuid), "", nil)
	}
	for _, unknown := range []string{"0f8b6c52-3a1e-4d9b-8a57-2c4f1e9d7b10", "shop-a", "1"} {
		if r := get(unknown); r.Status != 404 || r.ErrCode() != "tenant_not_found" {
			t.Fatalf("%s: %d %v", unknown, r.Status, r.Body)
		}
	}
	for status, want := range map[string]int{"lapsed": 200, "suspended": 403} {
		if _, err := e.DB.Admin.Exec(context.Background(),
			`UPDATE tenants SET status = $1::tenant_status_t WHERE id = $2`, status, e.A.ID); err != nil {
			t.Fatal(err)
		}
		r := get(e.A.UUID)
		if r.Status != want || (want == 403 && r.ErrCode() != "tenant_suspended") {
			t.Fatalf("%s: %d %v", status, r.Status, r.Body)
		}
	}
}
