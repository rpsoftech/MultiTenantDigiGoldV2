package flowtest_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pageconfig"
)

const pageAdmin = "/v1/admin/page-config"

// pageDoc is a valid config that carries brand, so a test can tell versions apart.
func pageDoc(brand string) map[string]any {
	var doc map[string]any
	if err := json.Unmarshal(pageconfig.DefaultConfig(brand), &doc); err != nil {
		panic(err)
	}
	return doc
}

func brandOf(t *testing.T, r flowtest.Resp) string {
	t.Helper()
	raw, _ := json.Marshal(r.Body["config"])
	for _, brand := range []string{"First", "Second", "Third", "Shop A", "Shop B"} {
		if strings.Contains(string(raw), `"brandName":"`+brand+`"`) {
			return brand
		}
	}
	t.Fatalf("no known brand in %s", raw)
	return ""
}

func save(brand string, base int) map[string]any {
	return map[string]any{"base_version": base, "config": pageDoc(brand)}
}

func TestPageConfigNewTenantGetsDefault(t *testing.T) {
	e := flowtest.New(t)
	for _, tn := range []struct {
		brand string
		r     flowtest.Resp
		uuid  string
	}{
		{"Shop A", e.CallTenant(t, e.A, "", http.MethodGet, "/v1/page-config", "", nil), e.A.UUID},
		{"Shop B", e.CallTenant(t, e.B, "", http.MethodGet, "/v1/page-config", "", nil), e.B.UUID},
	} {
		if tn.r.Status != 200 || tn.r.Int("version") != 0 || tn.r.Str("tenant_id") != tn.uuid {
			t.Fatalf("%s: %d %v", tn.brand, tn.r.Status, tn.r.Body)
		}
		if got := brandOf(t, tn.r); got != tn.brand {
			t.Fatalf("default brand %q, want the tenant name %q", got, tn.brand)
		}
	}
}

func TestPageConfigVersions(t *testing.T) {
	e := flowtest.New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	public := func() flowtest.Resp {
		return e.CallTenant(t, e.A, "", http.MethodGet, "/v1/page-config", "", nil)
	}

	for i, brand := range []string{"First", "Second"} {
		r := e.Call(t, owner, http.MethodPut, pageAdmin, "", save(brand, i))
		if r.Status != 200 || r.Int("version") != int64(i+1) {
			t.Fatalf("save %s: %d %v", brand, r.Status, r.Body)
		}
	}
	if r := public(); r.Int("version") != 2 || brandOf(t, r) != "Second" {
		t.Fatalf("live: %v", r.Body)
	}

	// A save made from an old version is refused and changes nothing, which also covers a retried save.
	for _, base := range []int{1, 0, 3} {
		if r := e.Call(t, owner, http.MethodPut, pageAdmin, "", save("Third", base)); r.Status != 409 || r.ErrCode() != "version_conflict" {
			t.Fatalf("base %d: %d %v", base, r.Status, r.Body)
		}
	}
	// A negative base is a malformed request, not a lost race.
	if r := e.Call(t, owner, http.MethodPut, pageAdmin, "", save("Third", -1)); r.Status != 400 || r.ErrCode() != "bad_body" {
		t.Fatalf("negative base: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, owner, http.MethodPost, pageAdmin+"/versions/1/restore", "", map[string]any{"base_version": -1}); r.Status != 400 || r.ErrCode() != "bad_body" {
		t.Fatalf("negative base on restore: %d %v", r.Status, r.Body)
	}
	if got := public().Header.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("cache control = %q", got)
	}
	bad := map[string]any{"base_version": 2, "config": map[string]any{"schemaVersion": 1}}
	if r := e.Call(t, owner, http.MethodPut, pageAdmin, "", bad); r.Status != 400 || r.ErrCode() != "invalid_config" {
		t.Fatalf("invalid: %d %v", r.Status, r.Body)
	}
	for _, body := range []any{map[string]any{"config": pageDoc("Third")}, map[string]any{"base_version": 2}} {
		if r := e.Call(t, owner, http.MethodPut, pageAdmin, "", body); r.Status != 400 {
			t.Fatalf("missing field: %d %v", r.Status, r.Body)
		}
	}
	if r := public(); r.Int("version") != 2 {
		t.Fatalf("refused saves must not publish: %v", r.Body)
	}

	list := e.Call(t, owner, http.MethodGet, pageAdmin+"/versions", "", nil)
	items, _ := list.Body["items"].([]any)
	if list.Status != 200 || len(items) != 2 || items[0].(map[string]any)["live"] != true || items[1].(map[string]any)["live"] != false {
		t.Fatalf("list: %d %v", list.Status, list.Body)
	}
	if r := e.Call(t, owner, http.MethodGet, pageAdmin+"/versions/1", "", nil); r.Status != 200 || brandOf(t, r) != "First" {
		t.Fatalf("get: %d %v", r.Status, r.Body)
	}
	for _, path := range []string{"/versions/9", "/versions/0", "/versions/x"} {
		if r := e.Call(t, owner, http.MethodGet, pageAdmin+path, "", nil); r.Status != 404 {
			t.Fatalf("%s: %d", path, r.Status)
		}
	}

	r := e.Call(t, owner, http.MethodPost, pageAdmin+"/versions/1/restore", "", map[string]any{"base_version": 2})
	if r.Status != 200 || r.Int("version") != 3 {
		t.Fatalf("restore: %d %v", r.Status, r.Body)
	}
	if r := public(); r.Int("version") != 3 || brandOf(t, r) != "First" {
		t.Fatalf("live after restore: %v", r.Body)
	}
	if r := e.Call(t, owner, http.MethodPost, pageAdmin+"/versions/9/restore", "", map[string]any{"base_version": 3}); r.Status != 404 {
		t.Fatalf("restore missing: %d", r.Status)
	}
	if n := e.Count(t, "SELECT count(*) FROM audit_logs WHERE entity = 'config_version'"); n != 3 {
		t.Fatalf("audit rows = %d, want 3", n)
	}
	if n := e.Count(t, "SELECT count(*) FROM config_versions WHERE tenant_id = $1 AND published_by IS NOT NULL", e.A.ID); n != 3 {
		t.Fatalf("versions with an author = %d, want 3", n)
	}
}

func TestPageConfigIsTenantIsolated(t *testing.T) {
	e := flowtest.New(t)
	ownerA := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	ownerB := e.Staff(t, e.B, "owner@b.test", auth.RoleOwner)
	if r := e.Call(t, ownerA, http.MethodPut, pageAdmin, "", save("First", 0)); r.Status != 200 {
		t.Fatalf("save: %d %v", r.Status, r.Body)
	}
	if r := e.CallTenant(t, e.B, "", http.MethodGet, "/v1/page-config", "", nil); r.Int("version") != 0 || brandOf(t, r) != "Shop B" {
		t.Fatalf("tenant B sees tenant A's config: %v", r.Body)
	}
	if r := e.Call(t, ownerB, http.MethodGet, pageAdmin+"/versions/1", "", nil); r.Status != 404 {
		t.Fatalf("tenant B reads tenant A's version: %d", r.Status)
	}
	if r := e.Call(t, ownerB, http.MethodPost, pageAdmin+"/versions/1/restore", "", map[string]any{"base_version": 0}); r.Status != 404 {
		t.Fatalf("tenant B restores tenant A's version: %d", r.Status)
	}
	// Tenant A's token is not a sign in on tenant B's domain.
	if r := e.CallTenant(t, e.B, ownerA.Token, http.MethodPut, pageAdmin, "", save("Second", 0)); r.Status != 401 {
		t.Fatalf("cross tenant token: %d", r.Status)
	}
}

func TestPageConfigOnlyTheOwnerSaves(t *testing.T) {
	e := flowtest.New(t)
	for _, s := range []flowtest.Session{
		e.Staff(t, e.A, "counter@a.test", auth.RoleCounterStaff),
		e.Staff(t, e.A, "books@a.test", auth.RoleAccountant),
		e.Customer(t, e.A, "9000000001"),
	} {
		if r := e.Call(t, s, http.MethodPut, pageAdmin, "", save("First", 0)); r.Status != 403 {
			t.Fatalf("save: %d", r.Status)
		}
		if r := e.Call(t, s, http.MethodGet, pageAdmin+"/versions", "", nil); r.Status != 403 {
			t.Fatalf("list: %d", r.Status)
		}
	}
	if r := e.CallTenant(t, e.A, "", http.MethodPut, pageAdmin, "", save("First", 0)); r.Status != 401 {
		t.Fatalf("anonymous save: %d", r.Status)
	}
}

// Saves made at the same moment from the same version: exactly one wins.
func TestPageConfigConcurrentSaves(t *testing.T) {
	e := flowtest.New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	statuses := make([]int, 6)
	var wg sync.WaitGroup
	for i := range statuses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := e.TryCall(owner, http.MethodPut, pageAdmin, "", save("First", 0))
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

// The API role cannot rewrite or remove what was saved.
func TestPageConfigVersionsAreImmutable(t *testing.T) {
	e := flowtest.New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	if r := e.Call(t, owner, http.MethodPut, pageAdmin, "", save("First", 0)); r.Status != 200 {
		t.Fatalf("save: %d %v", r.Status, r.Body)
	}
	for _, sql := range []string{"UPDATE config_versions SET config = '{}'", "DELETE FROM config_versions"} {
		err := e.DB.App.WithTenantTx(e.Ctx(e.A), func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, sql)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Fatalf("%s: %v", sql, err)
		}
	}
}
