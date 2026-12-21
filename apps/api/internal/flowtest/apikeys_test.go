package flowtest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/apikeys"
)

const keysPath = "/v1/admin/api-keys"

func makeKey(t *testing.T, e *Env, owner Session, name string, scopes ...string) (uuid, key string) {
	t.Helper()
	r := e.Call(t, owner, "POST", keysPath, "", map[string]any{"name": name, "scopes": scopes})
	if r.Status != 201 {
		t.Fatalf("create key: %d %v", r.Status, r.Body)
	}
	key = r.Str("key")
	e.tokens = append(e.tokens, key) // the end of every test checks that no event or log holds it
	return r.Str("uuid"), key
}

func whoami(e *Env, t *testing.T, key string) Resp {
	t.Helper()
	return e.CallTenant(t, e.A, key, "GET", "/integration/v1/whoami", "", nil)
}

func TestAPIKeyCreateListRevokeOverHTTP(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")

	r := e.Call(t, owner, "POST", keysPath, "", map[string]any{"name": " ERP sync ", "scopes": []string{"webhooks:read", "webhooks:read"}})
	if r.Status != 201 || r.Str("name") != "ERP sync" || r.Str("status") != "active" {
		t.Fatalf("create: %d %v", r.Status, r.Body)
	}
	key, id := r.Str("key"), r.Str("uuid")
	e.tokens = append(e.tokens, key)
	if !strings.HasPrefix(key, "dgk_"+r.Str("prefix")+"_") || len(id) != 36 {
		t.Fatalf("key %q prefix %q uuid %q", key, r.Str("prefix"), id)
	}
	if sc, _ := r.Body["scopes"].([]any); len(sc) != 1 {
		t.Fatalf("scopes were not de-duplicated: %v", r.Body["scopes"])
	}
	for _, k := range []string{"key_hash", "hash", "id", "tenant_id"} {
		if _, has := r.Body[k]; has {
			t.Fatalf("create answer has field %q", k)
		}
	}

	// The key works, and a call records its last use.
	if w := whoami(e, t, key); w.Status != 200 || w.Str("key_uuid") != id || w.Str("tenant_uuid") != e.A.UUID {
		t.Fatalf("whoami: %d %v", w.Status, w.Body)
	}
	l := e.Call(t, owner, "GET", keysPath, "", nil)
	items, _ := l.Body["items"].([]any)
	if l.Status != 200 || len(items) != 1 {
		t.Fatalf("list: %d %v", l.Status, l.Body)
	}
	if it := items[0].(map[string]any); it["last_used_at"] == nil || it["prefix"] != r.Str("prefix") {
		t.Fatalf("list item = %v", it)
	}
	raw, _ := json.Marshal(l.Body)
	noSecrets(t, "list answer", string(raw), key, key[13:])

	// Revoke: the next call is refused, a second revoke is a 404, the row stays for the history.
	if d := e.Call(t, owner, "DELETE", keysPath+"/"+id, "", nil); d.Status != 200 || d.Str("status") != "revoked" || d.Str("revoked_at") == "" {
		t.Fatalf("revoke: %d %v", d.Status, d.Body)
	}
	if w := whoami(e, t, key); w.Status != 401 {
		t.Fatalf("revoked key = %d, want 401", w.Status)
	}
	if d := e.Call(t, owner, "DELETE", keysPath+"/"+id, "", nil); d.Status != 404 {
		t.Fatalf("second revoke = %d", d.Status)
	}
	if n := e.Count(t, `SELECT count(*) FROM api_keys WHERE tenant_id = $1 AND status = 'revoked'`, e.A.ID); n != 1 {
		t.Fatalf("revoked rows = %d", n)
	}
}

func TestAPIKeyInputAndRoles(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	counterStaff := e.Staff(t, e.A, "counter@a.test", "counter_staff")
	cust := e.Customer(t, e.A, "9000000001")

	for name, body := range map[string]any{
		"no scopes": map[string]any{"name": "x", "scopes": []string{}}, "unknown scope": map[string]any{"name": "x", "scopes": []string{"god"}},
		"empty name": map[string]any{"name": "  ", "scopes": []string{"webhooks:read"}},
		"long name":  map[string]any{"name": strings.Repeat("n", 81), "scopes": []string{"webhooks:read"}},
	} {
		if r := e.Call(t, owner, "POST", keysPath, "", body); r.Status != 400 {
			t.Errorf("%s: %d %v", name, r.Status, r.Body)
		}
	}
	if e.Count(t, `SELECT count(*) FROM api_keys`) != 0 {
		t.Fatal("bad input stored a key")
	}
	for name, s := range map[string]Session{"counter staff": counterStaff, "customer": cust} {
		for _, call := range [][2]string{{"GET", keysPath}, {"POST", keysPath}, {"DELETE", keysPath + "/" + "0190f0d6-0000-7000-8000-000000000000"}} {
			if r := e.Call(t, s, call[0], call[1], "", map[string]any{"name": "x", "scopes": []string{"webhooks:read"}}); r.Status != 403 {
				t.Errorf("%s %s %s = %d, want 403", name, call[0], call[1], r.Status)
			}
		}
	}
	if r := e.CallTenant(t, e.A, "", "GET", keysPath, "", nil); r.Status != 401 {
		t.Fatalf("anonymous = %d", r.Status)
	}
	if r := e.Call(t, owner, "DELETE", keysPath+"/not-a-uuid", "", nil); r.Status != 404 {
		t.Fatalf("bad uuid = %d", r.Status)
	}
}

func TestAPIKeyTenantIsolation(t *testing.T) {
	e := New(t)
	ownerA := e.Staff(t, e.A, "owner@a.test", "owner")
	ownerB := e.Staff(t, e.B, "owner@b.test", "owner")
	idA, keyA := makeKey(t, e, ownerA, "a key", "webhooks:read")
	idB, keyB := makeKey(t, e, ownerB, "b key", "webhooks:read")

	// Each key reaches its own tenant, whatever host the request names.
	if w := e.CallTenant(t, e.B, keyA, "GET", "/integration/v1/whoami", "", nil); w.Status != 200 || w.Str("tenant_uuid") != e.A.UUID {
		t.Fatalf("key A on host B: %d %v", w.Status, w.Body)
	}
	if w := whoami(e, t, keyB); w.Status != 200 || w.Str("tenant_uuid") != e.B.UUID {
		t.Fatalf("key B on host A: %d %v", w.Status, w.Body)
	}
	// A tenant sees only its own keys and cannot revoke another's.
	l := e.Call(t, ownerA, "GET", keysPath, "", nil)
	if items, _ := l.Body["items"].([]any); len(items) != 1 || items[0].(map[string]any)["uuid"] != idA {
		t.Fatalf("tenant A list = %v", l.Body)
	}
	if d := e.Call(t, ownerA, "DELETE", keysPath+"/"+idB, "", nil); d.Status != 404 {
		t.Fatalf("revoke of another tenant's key = %d, want 404", d.Status)
	}
	if w := whoami(e, t, keyB); w.Status != 200 {
		t.Fatal("tenant A revoked tenant B's key")
	}
}

func TestAPIKeyRefusals(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	_, key := makeKey(t, e, owner, "k", "webhooks:read")

	flipped := key[:len(key)-1] + map[bool]string{true: "1", false: "0"}[key[len(key)-1] == '0']
	for name, tok := range map[string]string{"none": "", "garbage": "nope", "wrong secret": flipped,
		"unknown prefix": "dgk_zzzzzzzz_" + key[13:], "staff token is not a key": owner.Token} {
		if w := e.CallTenant(t, e.A, tok, "GET", "/integration/v1/whoami", "", nil); w.Status != 401 {
			t.Errorf("%s = %d, want 401", name, w.Status)
		}
	}
	// A key is not a staff or customer token: it opens no /v1 route.
	if r := e.CallTenant(t, e.A, key, "GET", keysPath, "", nil); r.Status != 401 {
		t.Fatalf("key on an admin route = %d, want 401", r.Status)
	}
	// The same key through the X-API-Key header.
	if w := e.TryCallKeyHeader(t, e.A.Domain, key); w != 200 {
		t.Fatalf("X-API-Key = %d", w)
	}
	// A suspended tenant's keys stop working at once; a lapsed tenant's still read.
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE tenants SET status = 'lapsed' WHERE id = $1`, e.A.ID); err != nil {
		t.Fatal(err)
	}
	if w := whoami(e, t, key); w.Status != 200 {
		t.Fatalf("lapsed tenant read = %d", w.Status)
	}
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE tenants SET status = 'suspended' WHERE id = $1`, e.A.ID); err != nil {
		t.Fatal(err)
	}
	if w := whoami(e, t, key); w.Status != 403 || w.ErrCode() != "tenant_suspended" {
		t.Fatalf("suspended tenant = %d %v", w.Status, w.Body)
	}
}

func TestAPIKeyLastUsedIsThrottled(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	_, key := makeKey(t, e, owner, "k", "webhooks:read")
	whoami(e, t, key)
	var first time.Time
	row := func() time.Time {
		var ts time.Time
		if err := e.DB.Admin.QueryRow(context.Background(), `SELECT last_used_at FROM api_key_usage`).Scan(&ts); err != nil {
			t.Fatal(err)
		}
		return ts
	}
	first = row()
	e.Clock.Advance(10 * time.Second)
	whoami(e, t, key)
	if !row().Equal(first) {
		t.Fatal("a second call within a minute rewrote the usage row")
	}
	e.Clock.Advance(2 * time.Minute)
	whoami(e, t, key)
	if !row().After(first) {
		t.Fatal("a call after a minute did not update the usage row")
	}
}

func TestAPIKeyStoredHashedAndNeverLogged(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	id, key := makeKey(t, e, owner, "k", "webhooks:read")
	whoami(e, t, key)
	whoami(e, t, key[:len(key)-1]+"0")
	e.Call(t, owner, "DELETE", keysPath+"/"+id, "", nil)

	secretPart := key[13:]
	var dump string
	for _, q := range []string{
		`SELECT coalesce(string_agg(t::text, ' '), '') FROM api_keys t`,
		`SELECT coalesce(string_agg(t::text, ' '), '') FROM api_key_usage t`,
		`SELECT coalesce(string_agg(t::text, ' '), '') FROM audit_logs t`,
		`SELECT coalesce(string_agg(t::text, ' '), '') FROM changelog.entries t`,
		`SELECT coalesce(string_agg(t::text, ' '), '') FROM events t`,
	} {
		if err := e.DB.Admin.QueryRow(context.Background(), q).Scan(&dump); err != nil {
			t.Fatal(err)
		}
		noSecrets(t, q, dump, key, secretPart)
	}
	noSecrets(t, "log", e.ConfigLog.String(), key, secretPart)
	// The hash column holds sha256 of the key and nothing else.
	var ok bool
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT key_hash = sha256(convert_to($1, 'UTF8')) FROM api_keys`, key).Scan(&ok); err != nil || !ok {
		t.Fatalf("stored hash is not sha256 of the key: %v %v", ok, err)
	}
	// The changelog holds the history of the key (who, scopes, revoked) but no hash.
	if n := e.Count(t, `SELECT count(*) FROM changelog.entries WHERE table_name = 'api_keys'`); n < 2 {
		t.Fatalf("change log entries for api_keys = %d", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM changelog.entries WHERE table_name = 'api_keys' AND data ? 'key_hash'`); n != 0 {
		t.Fatalf("%d change log entries hold the hash", n)
	}
	_ = apikeys.AllScopes
}
