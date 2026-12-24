package flowtest_test

import (
	"net/http"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
)

const anyUUID = "0198f000-0000-7000-8000-000000000000"

// What a platform user makes while acting as a shop must not outlive the session: no keys, webhooks, provider
// credentials, staff accounts or download links. Reading and taking access away stay possible.
func TestImpersonationCannotMakeCredentials(t *testing.T) {
	e := flowtest.New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	e.Staff(t, e.A, "clerk@a.test", auth.RoleCounterStaff)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)

	made := func(path string, body any) string {
		t.Helper()
		r := e.Call(t, owner, http.MethodPost, path, "", body)
		if r.Status != 201 {
			t.Fatalf("owner POST %s: %d %v", path, r.Status, r.Body)
		}
		return r.Str("uuid")
	}
	keyBody := map[string]any{"name": "erp", "scopes": []string{"webhooks:read"}}
	hookBody := map[string]any{"url": "https://erp.example.test/hook"}
	key := made("/v1/admin/api-keys", keyBody)
	hook := made("/v1/admin/webhooks", hookBody)
	provider := map[string]any{"provider": "whatsapp_cloud", "credentials": map[string]string{
		"phone_number_id": "1234567890", "access_token": "test-access-token-0001", "app_secret": "test-app-secret-0001"}}
	if r := e.Call(t, owner, http.MethodPut, "/v1/admin/provider-configs/whatsapp", "", provider); r.Status != 200 {
		t.Fatalf("owner provider config: %d %v", r.Status, r.Body)
	}
	var clerk string
	list := e.Call(t, owner, http.MethodGet, "/v1/admin/staff", "", nil)
	items, _ := list.Body["items"].([]any)
	for _, it := range items {
		if m := it.(map[string]any); m["email"] == "clerk@a.test" {
			clerk = m["uuid"].(string)
		}
	}
	if clerk == "" {
		t.Fatalf("no clerk: %v", list.Body)
	}

	// One text that changes when any credential of any tenant is made or changed.
	state := func() int {
		return e.Count(t, `SELECT ('x' || substr(md5(concat(
			(SELECT string_agg(k::text, ',' ORDER BY id) FROM api_keys k),
			(SELECT string_agg(w::text, ',' ORDER BY id) FROM webhook_endpoints w),
			(SELECT count(*) FROM webhook_deliveries),
			(SELECT string_agg(p::text, ',' ORDER BY id) FROM provider_configs p),
			(SELECT string_agg(s::text, ',' ORDER BY id) FROM staff_users s))), 1, 8))::bit(32)::int`)
	}

	token, _ := impersonate(t, e, god, e.A)
	before := state()
	as := func(method, path string, body any) flowtest.Resp {
		t.Helper()
		return e.CallTenant(t, e.A, token, method, path, "", body)
	}
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, "/v1/admin/api-keys", keyBody},
		{http.MethodPost, "/v1/admin/webhooks", hookBody},
		{http.MethodPatch, "/v1/admin/webhooks/" + hook, map[string]any{"url": "https://elsewhere.example.test/hook"}},
		{http.MethodPost, "/v1/admin/webhooks/" + hook + "/rotate-secret", nil},
		{http.MethodPost, "/v1/admin/webhooks/" + hook + "/test", nil},
		{http.MethodPut, "/v1/admin/provider-configs/whatsapp", provider},
		{http.MethodPost, "/v1/admin/staff", map[string]any{"email": "new@a.test", "role": auth.RoleOwner, "password": flowtest.Password}},
		{http.MethodPatch, "/v1/admin/staff/" + clerk, map[string]any{"password": "a different passphrase"}},
		{http.MethodPost, "/v1/admin/staff/" + clerk + "/reset-totp", nil},
		// A download link needs no login and can work for a day. The guard answers before the record is looked up.
		{http.MethodPost, "/v1/admin/exports/" + anyUUID + "/link", nil},
		{http.MethodPost, "/v1/admin/invoices/" + anyUUID + "/download-link", map[string]any{"ttl_seconds": 86400}},
	} {
		if r := as(c.method, c.path, c.body); r.Status != 403 || r.ErrCode() != "forbidden" {
			t.Errorf("%s %s while impersonating: %d %v", c.method, c.path, r.Status, r.Body)
		}
	}
	if state() != before {
		t.Error("an impersonation made or changed a credential")
	}

	for _, path := range []string{"/v1/admin/api-keys", "/v1/admin/webhooks", "/v1/admin/provider-configs"} {
		if r := as(http.MethodGet, path, nil); r.Status != 200 {
			t.Errorf("GET %s while impersonating: %d %v", path, r.Status, r.Body)
		}
	}
	for path, want := range map[string]int{"/v1/admin/api-keys/" + key: 200, "/v1/admin/webhooks/" + hook: 204,
		"/v1/admin/provider-configs/whatsapp": 200} {
		if r := as(http.MethodDelete, path, nil); r.Status != want {
			t.Errorf("DELETE %s while impersonating: %d %v", path, r.Status, r.Body)
		}
	}
}
