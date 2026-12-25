package flowtest_test

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
)

const newPassword = "a brand new platform password"

// anotherSession signs an enrolled platform user in once more.
func anotherSession(t *testing.T, e *flowtest.Env, a admin, password string) admin {
	t.Helper()
	l := pcall(t, e, "", http.MethodPost, "/auth/login", map[string]any{"email": a.email, "password": password})
	mfa, _ := l.Body["mfa"].(map[string]any)
	if l.Status != 200 || mfa == nil {
		t.Fatalf("login: %d %v", l.Status, l.Body)
	}
	r := pcall(t, e, "", http.MethodPost, "/auth/login/totp", map[string]any{"mfa_token": mfa["token"], "code": code(e, a)})
	if r.Status != 200 || r.Str("access_token") == "" {
		t.Fatalf("second step: %d %v", r.Status, r.Body)
	}
	a.token = r.Str("access_token")
	return a
}

func changeOwn(t *testing.T, e *flowtest.Env, a admin, current, next string) flowtest.Resp {
	t.Helper()
	return pcall(t, e, a.token, http.MethodPost, "/auth/password", map[string]any{"current_password": current, "new_password": next})
}

func platformMe(t *testing.T, e *flowtest.Env, token string) flowtest.Resp {
	t.Helper()
	return pcall(t, e, token, http.MethodGet, "/auth/me", nil)
}

func passwordLogin(t *testing.T, e *flowtest.Env, email, password string) int {
	t.Helper()
	return pcall(t, e, "", http.MethodPost, "/auth/login", map[string]any{"email": email, "password": password}).Status
}

func shopMe(t *testing.T, e *flowtest.Env, token string) int {
	t.Helper()
	return e.CallTenant(t, e.A, token, http.MethodGet, "/v1/auth/me", "", nil).Status
}

func TestPlatformUserChangesOwnPassword(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	other := anotherSession(t, e, god, flowtest.Password)
	otherShop, otherShopID := impersonate(t, e, other, e.A)
	ownShop, _ := impersonate(t, e, god, e.A)
	// A sign in that has passed the password step with the old password.
	half := pcall(t, e, "", http.MethodPost, "/auth/login", map[string]any{"email": god.email, "password": flowtest.Password})
	halfToken := half.Body["mfa"].(map[string]any)["token"]

	e.Clock.Advance(5 * time.Minute)
	if r := changeOwn(t, e, god, flowtest.Password, newPassword); r.Status != 403 || r.ErrCode() != "reverify_required" {
		t.Fatalf("without a fresh code: %d %v", r.Status, r.Body)
	}
	reverify(t, e, god)
	for name, c := range map[string]struct {
		current, next string
		status        int
		code          string
	}{
		"wrong current": {"not the password!", newPassword, 400, "wrong_password"},
		"too short":     {flowtest.Password, "short", 400, "weak_password"},
		"the same":      {flowtest.Password, flowtest.Password, 400, "same_password"},
		"missing":       {flowtest.Password, "", 400, "bad_body"},
	} {
		if r := changeOwn(t, e, god, c.current, c.next); r.Status != c.status || r.ErrCode() != c.code {
			t.Fatalf("%s: %d %v", name, r.Status, r.Body)
		}
	}
	// The impersonations of the earlier sessions have run out by now: start them again to see them end.
	otherShop, otherShopID = impersonate(t, e, other, e.A)
	ownShop, _ = impersonate(t, e, god, e.A)
	reverify(t, e, god)
	if r := changeOwn(t, e, god, flowtest.Password, newPassword); r.Status != 204 {
		t.Fatalf("change: %d %v", r.Status, r.Body)
	}

	if r := platformMe(t, e, god.token); r.Status != 200 {
		t.Fatalf("own session: %d", r.Status)
	}
	if r := platformMe(t, e, other.token); r.Status != 401 {
		t.Fatalf("other session: %d", r.Status)
	}
	if s := shopMe(t, e, otherShop); s != 401 {
		t.Fatalf("impersonation of the other session: %d", s)
	}
	if s := shopMe(t, e, ownShop); s != 200 {
		t.Fatalf("impersonation of this session: %d", s)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'impersonation_end' AND detail->>'session' = $1
		AND detail->>'reason' = 'password_changed'`, otherShopID); n != 1 {
		t.Fatalf("%d end rows", n)
	}
	if r := pcall(t, e, "", http.MethodPost, "/auth/login/totp", map[string]any{"mfa_token": halfToken, "code": code(e, god)}); r.Status != 401 {
		t.Fatalf("half finished sign in with the old password: %d %v", r.Status, r.Body)
	}
	if s := passwordLogin(t, e, god.email, flowtest.Password); s != 401 {
		t.Fatalf("old password: %d", s)
	}
	anotherSession(t, e, god, newPassword)
	if n := audits(t, e, "platform_password_changed"); n != 1 {
		t.Fatalf("%d change rows", n)
	}
	noSecrets(t, e, flowtest.Password, newPassword)
}

// noSecrets fails when an audit row holds one of the values.
func noSecrets(t *testing.T, e *flowtest.Env, values ...string) {
	t.Helper()
	for _, v := range values {
		if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE position($1 in coalesce(detail::text, '')) > 0`, v); n != 0 {
			t.Fatalf("%d audit rows hold a secret", n)
		}
	}
}

func TestPlatformPasswordChangeIsRateLimited(t *testing.T) {
	e := flowtest.New(t)
	sup := signUp(t, e, "help@platform.test", auth.PlatformSupport)
	reverify(t, e, sup)
	for range 5 {
		if r := changeOwn(t, e, sup, "not the password!", newPassword); r.ErrCode() != "wrong_password" {
			t.Fatalf("wrong: %d %v", r.Status, r.Body)
		}
	}
	if r := changeOwn(t, e, sup, flowtest.Password, newPassword); r.Status != 429 || r.ErrCode() != "rate_limited" {
		t.Fatalf("after five failures: %d %v", r.Status, r.Body)
	}
	// A support user changes their own password once the wait is over.
	e.Clock.Advance(16 * time.Minute)
	sup = anotherSession(t, e, sup, flowtest.Password)
	reverify(t, e, sup)
	if r := changeOwn(t, e, sup, flowtest.Password, newPassword); r.Status != 204 {
		t.Fatalf("support change: %d %v", r.Status, r.Body)
	}
}

func TestPlatformPasswordReset(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	lost := signUp(t, e, "lost@platform.test", auth.PlatformGod)
	sup := signUp(t, e, "help@platform.test", auth.PlatformSupport)
	lostShop, lostShopID := impersonate(t, e, lost, e.A)
	reset := func(by admin, target string) flowtest.Resp {
		return pcall(t, e, by.token, http.MethodPost, "/admins/"+target+"/password-reset", map[string]any{})
	}

	reverify(t, e, sup)
	if r := reset(sup, lost.uuid); r.Status != 403 || r.ErrCode() != "forbidden" {
		t.Fatalf("support: %d %v", r.Status, r.Body)
	}
	e.Clock.Advance(5 * time.Minute)
	if r := reset(god, lost.uuid); r.Status != 403 || r.ErrCode() != "reverify_required" {
		t.Fatalf("without a fresh code: %d %v", r.Status, r.Body)
	}
	reverify(t, e, god)
	if r := reset(god, god.uuid); r.Status != 409 || r.ErrCode() != "own_account" {
		t.Fatalf("own account: %d %v", r.Status, r.Body)
	}
	if r := reset(god, e.A.UUID); r.Status != 404 {
		t.Fatalf("no such account: %d %v", r.Status, r.Body)
	}
	lostShop, lostShopID = impersonate(t, e, lost, e.A)
	reverify(t, e, god)
	r := reset(god, lost.uuid)
	temporary := r.Str("temporary_password")
	if r.Status != 200 || len(temporary) < auth.MinPasswordLength*2 {
		t.Fatalf("reset: %d %v", r.Status, r.Body)
	}
	if again := reset(god, sup.uuid).Str("temporary_password"); again == "" || again == temporary {
		t.Fatalf("second reset gave %q", again)
	}
	noSecrets(t, e, temporary)
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'platform_password_reset' AND actor_id = $1 AND entity_id = $2`,
		god.id, lost.id); n != 1 {
		t.Fatalf("%d reset rows", n)
	}
	if strings.Contains(e.ConfigLog.String(), temporary) {
		t.Fatal("the temporary password is in the log")
	}

	// Every session and impersonation of the account is over, and so is the old password.
	if platformMe(t, e, lost.token).Status != 401 || shopMe(t, e, lostShop) != 401 {
		t.Fatal("the reset left access behind")
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'impersonation_end' AND detail->>'session' = $1
		AND detail->>'reason' = 'password_reset'`, lostShopID); n != 1 {
		t.Fatalf("%d end rows", n)
	}
	if s := passwordLogin(t, e, lost.email, flowtest.Password); s != 401 {
		t.Fatalf("old password: %d", s)
	}

	// With the temporary password nothing works before it is changed.
	lost = anotherSession(t, e, lost, temporary)
	me := platformMe(t, e, lost.token)
	if me.Status != 200 || me.Body["password_change_required"] != true {
		t.Fatalf("me: %d %v", me.Status, me.Body)
	}
	app := appWith(t, e, func(d *server.Deps) {})
	allowed := []string{"GET /platform/v1/auth/me", "POST /platform/v1/auth/logout", "POST /platform/v1/auth/reverify",
		"POST /platform/v1/auth/password"}
	reverify(t, e, lost)
	routes := append(platformRoutes(e), "GET /platform/v1/support/tickets")
	for _, route := range routes {
		if slices.Contains(publicRoutes, route) || slices.Contains(allowed, route) {
			continue
		}
		method, path, _ := strings.Cut(route, " ")
		path = strings.NewReplacer(":tenant", e.A.UUID, ":uuid", god.uuid, ":version", "1", ":kind", "whatsapp", ":domain", e.A.Domain).Replace(path)
		s, body := send(t, app, "platform.test", lost.token, method, path, "")
		if s != 403 || !strings.Contains(body, `"password_change_required"`) {
			t.Errorf("%s before the change: %d %s", route, s, body)
		}
	}
	if r := changeOwn(t, e, lost, temporary, temporary); r.ErrCode() != "same_password" {
		t.Fatalf("keeping the temporary password: %d %v", r.Status, r.Body)
	}
	if r := changeOwn(t, e, lost, temporary, newPassword); r.Status != 204 {
		t.Fatalf("change: %d %v", r.Status, r.Body)
	}
	if r := pcall(t, e, lost.token, http.MethodGet, "/tenants", nil); r.Status != 200 {
		t.Fatalf("after the change: %d %v", r.Status, r.Body)
	}
	if platformMe(t, e, lost.token).Body["password_change_required"] != false {
		t.Fatal("the account is still marked")
	}
}

func TestPlatformAuditTrail(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	sup := signUp(t, e, "help@platform.test", auth.PlatformSupport)
	// Act, change a setting, end.
	token, _ := impersonate(t, e, god, e.A)
	if r := e.CallTenant(t, e.A, token, http.MethodPut, pageAdmin, "", save("First", 0)); r.Status != 200 {
		t.Fatalf("change a setting: %d %v", r.Status, r.Body)
	}
	if r := e.CallTenant(t, e.A, token, http.MethodPost, "/v1/auth/logout", "", nil); r.Status != 204 {
		t.Fatalf("end: %d %v", r.Status, r.Body)
	}
	if s := shopMe(t, e, token); s != 401 {
		t.Fatalf("after the end: %d", s)
	}
	// A shop's own rows are not the platform's business.
	e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)

	if r := pcall(t, e, sup.token, http.MethodGet, "/audit", nil); r.Status != 403 {
		t.Fatalf("support: %d %v", r.Status, r.Body)
	}
	var all []map[string]any
	after := ""
	for pages := 0; ; pages++ {
		r := pcall(t, e, god.token, http.MethodGet, "/audit?limit=2"+after, nil)
		if r.Status != 200 || pages > 20 {
			t.Fatalf("page %d: %d %v", pages, r.Status, r.Body)
		}
		items := r.Body["items"].([]any)
		if len(items) > 2 {
			t.Fatalf("%d items for limit 2", len(items))
		}
		for _, i := range items {
			all = append(all, i.(map[string]any))
		}
		next := r.Str("next")
		if next == "" {
			break
		}
		after = "&after=" + next
	}
	var actions []string
	for _, i := range all {
		actions = append(actions, i["action"].(string))
	}
	// Newest first. The platform's two accounts were made and enrolled before the visit.
	want := []string{"impersonation_end", "impersonation_request", "page_config.save", "impersonation_request", "impersonation_start",
		"platform_totp_enabled", "platform_admin_created", "platform_totp_enabled", "platform_admin_created"}
	if !slices.Equal(actions, want) {
		t.Fatalf("actions %v, want %v", actions, want)
	}
	shop := func(i map[string]any) any { s, _ := i["shop"].(map[string]any); return s["uuid"] }
	for _, n := range []int{0, 2, 4} { // end, the change, start
		if all[n]["actor"] != god.email || shop(all[n]) != e.A.UUID {
			t.Fatalf("row %d: %v", n, all[n])
		}
	}
	if d, _ := all[4]["detail"].(map[string]any); d["reason"] != "shop asked for help" {
		t.Fatalf("start: %v", all[4])
	}
	// Modules write what they like in a row's detail. The list passes only the keys it knows.
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'page_config.save' AND detail ? 'version'`); n != 1 {
		t.Fatalf("%d saved rows with a detail of their own", n)
	}
	if all[2]["detail"] != nil {
		t.Fatalf("the change shows a detail nobody listed: %v", all[2])
	}
	if all[6]["account"] != sup.email || all[6]["actor"] != nil || all[6]["shop"] != nil {
		t.Fatalf("account row: %v", all[6])
	}
	raw, err := json.Marshal(all)
	if err != nil {
		t.Fatal(err)
	}
	for _, not := range []string{"actor_id", "tenant_id", "entity_id", `"id"`, "password", "dgi_", "dgp_", "hash", "secret"} {
		if strings.Contains(string(raw), not) {
			t.Errorf("the list holds %q: %s", not, raw)
		}
	}
	first := pcall(t, e, god.token, http.MethodGet, "/audit?limit=1", nil).Str("next")
	forged := "A" + first[1:]
	if forged == first {
		forged = "B" + first[1:]
	}
	for _, bad := range []string{"after=1", "after=not-a-cursor", "after=" + forged, "limit=0"} {
		if r := pcall(t, e, god.token, http.MethodGet, "/audit?"+bad, nil); r.Status != 400 {
			t.Errorf("%s: %d %v", bad, r.Status, r.Body)
		}
	}
}

func TestShopPanelLearnsThePlatformAndTheTimeLeft(t *testing.T) {
	e := flowtest.New(t)
	app := appWith(t, e, func(d *server.Deps) { d.Domains = tenancy.DomainPolicy{PlatformDomain: "gold.example"} })
	// The shop's acting page asks before anybody is signed in, on the shop's own domain.
	if s, b := send(t, app, e.A.Domain, "", http.MethodGet, "/platform/v1/shop-panel", ""); s != 200 || !strings.Contains(b, `"platform_domain":"gold.example"`) {
		t.Fatalf("shop panel: %d %s", s, b)
	}
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	token, _ := impersonate(t, e, god, e.A)
	e.Clock.Advance(5 * time.Minute)
	me := e.CallTenant(t, e.A, token, http.MethodGet, "/v1/auth/me", "", nil)
	if left, _ := me.Body["expires_in_seconds"].(float64); me.Status != 200 || left != 600 {
		t.Fatalf("time left: %d %v", me.Status, me.Body)
	}
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	if r := e.CallTenant(t, e.A, owner.Token, http.MethodGet, "/v1/auth/me", "", nil); r.Body["expires_in_seconds"] != nil {
		t.Fatalf("a staff session: %v", r.Body)
	}
}
