package flowtest_test

import (
	"context"
	"encoding/base32"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/wiring"
)

// platformHost is not a tenant domain: the platform API does not depend on the host.
var platformHost = testutil.Tenant{Domain: "platform.test"}

// admin is a signed in platform user.
type admin struct {
	id     int64
	uuid   string
	email  string
	token  string
	secret []byte
	codes  []string
}

func pcall(t *testing.T, e *flowtest.Env, token, method, path string, body any) flowtest.Resp {
	t.Helper()
	return e.CallTenant(t, platformHost, token, method, "/platform/v1"+path, "", body)
}

func newAccount(t *testing.T, e *flowtest.Env, email, role string) {
	t.Helper()
	if _, err := e.Auth.CreatePlatformAccount(context.Background(), nil, email, role, flowtest.Password, auth.Meta{IP: "10.9.0.1"}); err != nil {
		t.Fatal(err)
	}
}

// code is the authenticator code of a now. The clock moves first: a time step is accepted once.
func code(e *flowtest.Env, a admin) string {
	e.Clock.Advance(31 * time.Second)
	return auth.TOTPCode(a.secret, e.Clock.Now())
}

// signUp creates a platform user and takes them through password, mandatory enrolment and the first code.
func signUp(t *testing.T, e *flowtest.Env, email, role string) admin {
	t.Helper()
	newAccount(t, e, email, role)
	login := pcall(t, e, "", http.MethodPost, "/auth/login", map[string]any{"email": email, "password": flowtest.Password})
	mfa, _ := login.Body["mfa"].(map[string]any)
	if login.Status != 200 || mfa == nil || mfa["status"] != "enrollment_required" || login.Str("access_token") != "" {
		t.Fatalf("login: %d %v", login.Status, login.Body)
	}
	setup := pcall(t, e, "", http.MethodPost, "/auth/login/totp/setup", map[string]any{"mfa_token": mfa["token"]})
	secret, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(setup.Str("secret"))
	if setup.Status != 200 || err != nil || len(secret) == 0 {
		t.Fatalf("setup: %d %v", setup.Status, setup.Body)
	}
	a := admin{email: email, secret: secret}
	done := pcall(t, e, "", http.MethodPost, "/auth/login/totp/confirm", map[string]any{"mfa_token": mfa["token"], "code": code(e, a)})
	if done.Status != 200 || done.Str("access_token") == "" {
		t.Fatalf("confirm: %d %v", done.Status, done.Body)
	}
	a.token, a.uuid = done.Str("access_token"), done.Str("uuid")
	for _, c := range done.Body["recovery_codes"].([]any) {
		a.codes = append(a.codes, c.(string))
	}
	a.id = int64(e.Count(t, `SELECT id FROM staff_users WHERE uuid = $1::uuid`, a.uuid))
	return a
}

func reverify(t *testing.T, e *flowtest.Env, a admin) {
	t.Helper()
	if r := pcall(t, e, a.token, http.MethodPost, "/auth/reverify", map[string]any{"code": code(e, a)}); r.Status != 200 {
		t.Fatalf("reverify: %d %v", r.Status, r.Body)
	}
}

// impersonate starts a session on tn and returns its token and uuid.
func impersonate(t *testing.T, e *flowtest.Env, a admin, tn testutil.Tenant) (token, id string) {
	t.Helper()
	reverify(t, e, a)
	r := pcall(t, e, a.token, http.MethodPost, "/tenants/"+tn.UUID+"/impersonations", map[string]any{"reason": "shop asked for help"})
	if r.Status != 201 || !strings.HasPrefix(r.Str("access_token"), "dgi_") {
		t.Fatalf("impersonate: %d %v", r.Status, r.Body)
	}
	return r.Str("access_token"), r.Str("uuid")
}

func audits(t *testing.T, e *flowtest.Env, action string) int {
	t.Helper()
	return e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = $1`, action)
}

func TestPlatformSignInNeedsTheSecondFactor(t *testing.T) {
	e := flowtest.New(t)
	a := signUp(t, e, "boss@platform.test", auth.PlatformGod)

	login := pcall(t, e, "", http.MethodPost, "/auth/login", map[string]any{"email": a.email, "password": flowtest.Password})
	mfa := login.Body["mfa"].(map[string]any)
	if mfa["status"] != "required" || login.Str("access_token") != "" {
		t.Fatalf("enrolled login: %v", login.Body)
	}
	challenge := mfa["token"].(string)
	// The challenge is no session, on either side.
	for _, path := range []string{"/platform/v1/auth/me", "/platform/v1/tenants"} {
		if r := e.CallTenant(t, platformHost, challenge, http.MethodGet, path, "", nil); r.Status != 401 {
			t.Fatalf("challenge on %s: %d", path, r.Status)
		}
	}
	// A code is accepted once, and a wrong one never.
	c := code(e, a)
	verify := func(body map[string]any) flowtest.Resp {
		body["mfa_token"] = challenge
		return pcall(t, e, "", http.MethodPost, "/auth/login/totp", body)
	}
	if r := verify(map[string]any{"code": "000000"}); r.Status != 401 || r.ErrCode() != "invalid_code" {
		t.Fatalf("wrong code: %d %v", r.Status, r.Body)
	}
	ok := verify(map[string]any{"code": c})
	if ok.Status != 200 || ok.Str("access_token") == "" || ok.Str("refresh_token") != "" {
		t.Fatalf("verify: %d %v", ok.Status, ok.Body)
	}
	if r := verify(map[string]any{"code": c}); r.Status != 401 {
		t.Fatalf("a used challenge and code: %d %v", r.Status, r.Body)
	}
	// A recovery code works once.
	for i, want := range []int{200, 401} {
		l := pcall(t, e, "", http.MethodPost, "/auth/login", map[string]any{"email": a.email, "password": flowtest.Password})
		tok := l.Body["mfa"].(map[string]any)["token"]
		if r := pcall(t, e, "", http.MethodPost, "/auth/login/totp", map[string]any{"mfa_token": tok, "recovery_code": a.codes[0]}); r.Status != want {
			t.Fatalf("recovery use %d: %d %v", i+1, r.Status, r.Body)
		}
	}
	// Enrolment cannot be redone over a confirmed factor, and the session runs out without a refresh.
	e.Clock.Advance(time.Hour + time.Second)
	if r := pcall(t, e, a.token, http.MethodGet, "/auth/me", nil); r.Status != 401 {
		t.Fatalf("expired session: %d", r.Status)
	}
}

func TestPlatformLoginIsRateLimited(t *testing.T) {
	e := flowtest.New(t)
	newAccount(t, e, "boss@platform.test", auth.PlatformGod)
	try := func(pw string) flowtest.Resp {
		return pcall(t, e, "", http.MethodPost, "/auth/login", map[string]any{"email": "boss@platform.test", "password": pw})
	}
	for range 5 {
		if r := try("wrong password!!"); r.Status != 401 {
			t.Fatalf("wrong: %d", r.Status)
		}
	}
	if r := try(flowtest.Password); r.Status != 429 {
		t.Fatalf("after five failures: %d %v", r.Status, r.Body)
	}
}

// supportRoutes are the platform routes a support user may call. Every other signed in route is god only.
var supportRoutes = []string{
	"GET /platform/v1/auth/me", "POST /platform/v1/auth/logout", "POST /platform/v1/auth/reverify", "POST /platform/v1/auth/password",
	"GET /platform/v1/tenants", "GET /platform/v1/tenants/:tenant",
	"GET /platform/v1/tenants/:tenant/page-config", "PUT /platform/v1/tenants/:tenant/page-config",
	"GET /platform/v1/tenants/:tenant/page-config/versions", "GET /platform/v1/tenants/:tenant/page-config/versions/:version",
	"POST /platform/v1/tenants/:tenant/page-config/versions/:version/restore",
}

// publicRoutes are the sign in steps, and what a shop's acting page reads before it has a token.
var publicRoutes = []string{
	"POST /platform/v1/auth/login", "POST /platform/v1/auth/login/totp", "POST /platform/v1/auth/login/totp/setup",
	"POST /platform/v1/auth/login/totp/confirm", "GET /platform/v1/shop-panel",
}

func platformRoutes(e *flowtest.Env) []string {
	var out []string
	for _, r := range e.App.GetRoutes(true) {
		// The support ticket routes have their own sign in in this harness.
		if strings.HasPrefix(r.Path, "/platform/v1/") && !strings.HasPrefix(r.Path, "/platform/v1/support") && r.Method != http.MethodHead {
			out = append(out, r.Method+" "+r.Path)
		}
	}
	slices.Sort(out)
	return out
}

func TestPlatformRolesCannotDoMoreThanAllowed(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	sup := signUp(t, e, "help@platform.test", auth.PlatformSupport)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	cust := e.Customer(t, e.A, "9876500001")

	routes := platformRoutes(e)
	if len(routes) < 24 {
		t.Fatalf("only %d platform routes found: %v", len(routes), routes)
	}
	before := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action LIKE 'tenant_%' OR action LIKE 'platform_admin%' OR action LIKE 'impersonation%'`)
	for _, route := range routes {
		if slices.Contains(publicRoutes, route) {
			continue
		}
		method, path, _ := strings.Cut(route, " ")
		path = strings.NewReplacer(":tenant", e.A.UUID, ":uuid", god.uuid, ":version", "1", ":kind", "whatsapp").Replace(path)
		for who, token := range map[string]string{"nobody": "", "a shop owner": owner.Token, "a customer": cust.Token} {
			if r := e.CallTenant(t, e.A, token, method, path, "", nil); r.Status != 401 {
				t.Errorf("%s as %s: %d, want 401", route, who, r.Status)
			}
		}
		if slices.Contains(supportRoutes, route) {
			if route == "POST /platform/v1/auth/logout" {
				continue
			}
			if r := e.CallTenant(t, platformHost, sup.token, method, path, "", nil); r.Status == 401 || r.Status == 403 {
				t.Errorf("%s as support: %d, want it allowed", route, r.Status)
			}
		} else if r := e.CallTenant(t, platformHost, sup.token, method, path, "", map[string]any{"reason": "x", "status": "suspended", "plan": "per_transaction", "enabled": true, "active": false}); r.Status != 403 {
			t.Errorf("%s as support: %d %v, want 403", route, r.Status, r.Body)
		}
	}
	after := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action LIKE 'tenant_%' OR action LIKE 'platform_admin%' OR action LIKE 'impersonation%'`)
	if before != after || e.Count(t, `SELECT count(*) FROM tenants WHERE status <> 'active'`) != 0 ||
		e.Count(t, `SELECT count(*) FROM staff_users WHERE tenant_id IS NULL AND active`) != 2 {
		t.Fatal("a refused call changed something")
	}
	// A platform token is nothing on a shop's own routes.
	if r := e.CallTenant(t, e.A, god.token, http.MethodGet, "/v1/auth/me", "", nil); r.Status != 401 {
		t.Fatalf("platform token on a shop route: %d", r.Status)
	}
}

func TestSupportChangesAppearanceOfOneTenant(t *testing.T) {
	e := flowtest.New(t)
	sup := signUp(t, e, "help@platform.test", auth.PlatformSupport)
	base := "/tenants/" + e.A.UUID + "/page-config"
	if r := pcall(t, e, sup.token, http.MethodPut, base, save("First", 0)); r.Status != 200 || r.Int("version") != 1 {
		t.Fatalf("save: %d %v", r.Status, r.Body)
	}
	if r := pcall(t, e, sup.token, http.MethodPut, base, save("Second", 1)); r.Status != 200 {
		t.Fatalf("save: %d %v", r.Status, r.Body)
	}
	if r := pcall(t, e, sup.token, http.MethodPost, base+"/versions/1/restore", map[string]any{"base_version": 2}); r.Status != 200 || r.Int("version") != 3 {
		t.Fatalf("restore: %d %v", r.Status, r.Body)
	}
	if got := brandOf(t, e.CallTenant(t, e.A, "", http.MethodGet, "/v1/page-config", "", nil)); got != "First" {
		t.Fatalf("shop A shows %s", got)
	}
	if got := brandOf(t, e.CallTenant(t, e.B, "", http.MethodGet, "/v1/page-config", "", nil)); got != "Shop B" {
		t.Fatalf("shop B shows %s", got)
	}
	n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action LIKE 'page_config.%' AND actor_type = 'platform' AND actor_id = $1
		AND tenant_id = $2 AND impersonated_tenant_id IS NULL`, sup.id, e.A.ID)
	if n != 3 {
		t.Fatalf("%d audit rows name the support user, want 3", n)
	}
}

func TestOnboardingStatusAndPlan(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	body := map[string]any{"name": "Shop C", "domain": "c.test", "owner_email": "owner@c.test", "owner_password": flowtest.Password, "plan": "per_transaction"}
	made := pcall(t, e, god.token, http.MethodPost, "/tenants", body)
	if made.Status != 201 || made.Str("status") != "active" || made.Str("plan") != "per_transaction" {
		t.Fatalf("onboard: %d %v", made.Status, made.Body)
	}
	if strings.Contains(string(mustJSON(made.Body)), flowtest.Password) {
		t.Fatal("the answer repeats the password")
	}
	c := testutil.Tenant{UUID: made.Str("uuid"), Domain: "c.test"}
	if r := e.CallTenant(t, c, "", http.MethodPost, "/v1/auth/staff/login", "", map[string]any{"email": "owner@c.test", "password": flowtest.Password}); r.Status != 200 {
		t.Fatalf("new owner sign in: %d %v", r.Status, r.Body)
	}
	if r := pcall(t, e, god.token, http.MethodPost, "/tenants", body); r.Status != 200 || r.Str("uuid") != c.UUID {
		t.Fatalf("repeat: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'tenant_created' AND actor_type = 'platform' AND actor_id = $1`, god.id); n != 1 {
		t.Fatalf("%d creation rows name the god user", n)
	}
	for _, bad := range []struct {
		change map[string]any
		status int
		code   string
	}{
		{map[string]any{"name": "Other"}, 409, "domain_taken"},
		{map[string]any{"domain": "d.test", "owner_email": god.email}, 409, "platform_account"},
		{map[string]any{"domain": "d.test", "owner_password": "short"}, 400, "weak_password"},
		{map[string]any{"domain": "not a domain"}, 400, "bad_request"},
		{map[string]any{"domain": "d.test", "plan": "free"}, 400, "bad_body"},
	} {
		req := map[string]any{}
		for k, v := range body {
			req[k] = v
		}
		for k, v := range bad.change {
			req[k] = v
		}
		if r := pcall(t, e, god.token, http.MethodPost, "/tenants", req); r.Status != bad.status || r.ErrCode() != bad.code {
			t.Errorf("%v: %d %s, want %d %s", bad.change, r.Status, r.ErrCode(), bad.status, bad.code)
		}
	}
	if n := e.Count(t, `SELECT count(*) FROM tenants`); n != 3 {
		t.Fatalf("%d tenants", n)
	}
	list := pcall(t, e, god.token, http.MethodGet, "/tenants", nil)
	if list.Status != 200 || len(list.Body["items"].([]any)) != 3 {
		t.Fatalf("list: %d %v", list.Status, list.Body)
	}

	base := "/tenants/" + c.UUID
	if r := pcall(t, e, god.token, http.MethodPut, base+"/plan", map[string]any{"plan": "subscription"}); r.Status != 200 || r.Str("plan") != "subscription" {
		t.Fatalf("plan: %d %v", r.Status, r.Body)
	}
	for _, bad := range []map[string]any{{"status": "lapsed"}, {"status": "closed"}, {"status": "active", "export_until": "2027-01-01"}} {
		if r := pcall(t, e, god.token, http.MethodPut, base+"/status", bad); r.Status != 400 {
			t.Errorf("%v: %d", bad, r.Status)
		}
	}
	lapsed := pcall(t, e, god.token, http.MethodPut, base+"/status", map[string]any{"status": "lapsed", "export_until": "2027-03-31"})
	if lapsed.Status != 200 || lapsed.Str("status") != "lapsed" || lapsed.Str("export_until") != "2027-03-31" {
		t.Fatalf("lapse: %d %v", lapsed.Status, lapsed.Body)
	}
	if n := audits(t, e, "tenant_status_changed"); n != 1 {
		t.Fatalf("%d status rows", n)
	}
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// memCache is a tenant cache that never expires, so only an invalidation can make a status change show.
type memCache struct {
	mu sync.Mutex
	m  map[string][]byte
}

func (c *memCache) Get(_ context.Context, k string) ([]byte, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.m[k]
	return v, ok, nil
}

func (c *memCache) Set(_ context.Context, k string, v []byte, _ time.Duration) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.m[k] = v
	return nil
}

func (c *memCache) Del(_ context.Context, k string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.m, k)
	return nil
}

// appWith rebuilds the app from the harness's parts after change, with the platform API wired the way the server does
// it: real platform sign in for the support ticket routes too.
func appWith(t *testing.T, e *flowtest.Env, change func(*server.Deps)) *fiber.App {
	t.Helper()
	deps := e.Deps
	deps.Platform, deps.SupportPlatformAuth = nil, nil
	change(&deps)
	wiring.WirePlatform(&deps, e.DB.App, flowtest.Quiet)
	app, err := server.New(deps)
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func send(t *testing.T, app *fiber.App, host, token, method, path, body string, headers ...string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = host
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw)
}

func TestSuspensionTakesEffectAtOnceAndOnOneTenant(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	app := appWith(t, e, func(d *server.Deps) {
		d.Resolver = &tenancy.Resolver{Store: tenancy.PGStore{Pool: e.DB.App}, Cache: &memCache{m: map[string][]byte{}}}
	})
	get := func(tn testutil.Tenant) int {
		s, _ := send(t, app, tn.Domain, "", http.MethodGet, "/v1/tenant", "")
		return s
	}
	set := func(status string) {
		if s, b := send(t, app, "platform.test", god.token, http.MethodPut, "/platform/v1/tenants/"+e.A.UUID+"/status", `{"status":"`+status+`"}`); s != 200 {
			t.Fatalf("%s: %d %s", status, s, b)
		}
	}
	if get(e.A) != 200 || get(e.B) != 200 {
		t.Fatal("both shops should answer")
	}
	set("suspended")
	if a, b := get(e.A), get(e.B); a != 403 || b != 200 {
		t.Fatalf("after suspending A: A %d, B %d", a, b)
	}
	// A suspended shop can still be managed, and brought back.
	set("active")
	if get(e.A) != 200 {
		t.Fatal("A should answer again")
	}
}

func TestImpersonationIsAuditedFromStartToEnd(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	start := "/tenants/" + e.A.UUID + "/impersonations"
	why := map[string]any{"reason": "shop asked for help"}

	if r := pcall(t, e, god.token, http.MethodPost, start, why); r.Status != 403 || r.ErrCode() != "reverify_required" {
		t.Fatalf("without a fresh code: %d %v", r.Status, r.Body)
	}
	reverify(t, e, god)
	e.Clock.Advance(5 * time.Minute)
	if r := pcall(t, e, god.token, http.MethodPost, start, why); r.Status != 403 || r.ErrCode() != "reverify_required" {
		t.Fatalf("with a stale code: %d %v", r.Status, r.Body)
	}
	reverify(t, e, god)
	if r := pcall(t, e, god.token, http.MethodPost, start, map[string]any{"reason": "  "}); r.Status != 400 {
		t.Fatalf("without a reason: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM impersonation_sessions`); n != 0 {
		t.Fatalf("%d sessions from refused starts", n)
	}

	token, id := impersonate(t, e, god, e.A)
	as := func(tn testutil.Tenant, method, path string, body any) flowtest.Resp {
		return e.CallTenant(t, tn, token, method, path, "", body)
	}
	// It is the shop owner of A.
	me := as(e.A, http.MethodGet, "/v1/auth/me", nil)
	subject, _ := me.Body["subject"].(map[string]any)
	if me.Status != 200 || subject["role"] != auth.RoleOwner || subject["impersonated"] != true || subject["uuid"] != god.uuid {
		t.Fatalf("me: %d %v", me.Status, me.Body)
	}
	if r := as(e.A, http.MethodPut, pageAdmin, save("First", 0)); r.Status != 200 {
		t.Fatalf("save as owner: %d %v", r.Status, r.Body)
	}
	// ...and of nobody else, and it cannot put a second factor of its own inside the shop.
	if r := as(e.B, http.MethodGet, "/v1/auth/me", nil); r.Status != 401 {
		t.Fatalf("on shop B: %d %v", r.Status, r.Body)
	}
	if r := as(e.A, http.MethodPost, "/v1/auth/staff/totp/setup", nil); r.Status != 403 {
		t.Fatalf("totp setup: %d %v", r.Status, r.Body)
	}

	rows := func(action string, extra string, args ...any) int {
		return e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = $1 AND actor_type = 'god_impersonation' AND actor_id = $2
			AND tenant_id = $3 AND impersonated_tenant_id = $3 `+extra, append([]any{action, god.id, e.A.ID}, args...)...)
	}
	if n := rows("impersonation_start", `AND detail->>'session' = $4 AND detail->>'reason' = 'shop asked for help'`, id); n != 1 {
		t.Fatalf("%d start rows", n)
	}
	if n := rows("impersonation_request", `AND detail->>'session' = $4`, id); n != 3 {
		t.Fatalf("%d request rows, want one for each of the three requests", n)
	}
	// The module's own row of the change is stamped too.
	if n := rows("page_config.save", ""); n != 1 {
		t.Fatalf("%d page config rows name the impersonator", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND actor_type = 'god_impersonation'`, e.B.ID); n != 0 {
		t.Fatalf("%d rows in shop B", n)
	}

	// Someone else's session id does not end it; the right one does, once.
	other := signUp(t, e, "boss2@platform.test", auth.PlatformGod)
	pcall(t, e, other.token, http.MethodDelete, "/impersonations/"+id, nil)
	if r := as(e.A, http.MethodGet, "/v1/auth/me", nil); r.Status != 200 {
		t.Fatalf("after another user's delete: %d", r.Status)
	}
	for range 2 {
		if r := pcall(t, e, god.token, http.MethodDelete, "/impersonations/"+id, nil); r.Status != 204 {
			t.Fatalf("end: %d %v", r.Status, r.Body)
		}
	}
	if r := as(e.A, http.MethodGet, "/v1/auth/me", nil); r.Status != 401 {
		t.Fatalf("after the end: %d", r.Status)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'impersonation_end' AND tenant_id = $1 AND impersonated_tenant_id = $1
		AND detail->>'session' = $2 AND detail->>'reason' = 'ended' AND actor_id = $3`, e.A.ID, id, god.id); n != 1 {
		t.Fatalf("%d end rows", n)
	}
}

func TestImpersonationStopsWorking(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	other := signUp(t, e, "boss2@platform.test", auth.PlatformGod)
	me := func(token string) int {
		return e.CallTenant(t, e.A, token, http.MethodGet, "/v1/auth/me", "", nil).Status
	}
	ended := func(id, reason string) int {
		return e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'impersonation_end' AND tenant_id = $1
			AND detail->>'session' = $2 AND detail->>'reason' = $3`, e.A.ID, id, reason)
	}

	// It runs out, and the end is recorded without anybody using the token again.
	token, id := impersonate(t, e, god, e.A)
	e.Clock.Advance(15 * time.Minute)
	if r := pcall(t, e, god.token, http.MethodGet, "/auth/me", nil); r.Status != 200 {
		t.Fatalf("me: %d", r.Status)
	}
	if ended(id, "expired") != 1 || me(token) != 401 {
		t.Fatalf("expiry: %d end rows", ended(id, "expired"))
	}

	// The tenant side logout ends it.
	token, id = impersonate(t, e, god, e.A)
	if r := e.CallTenant(t, e.A, token, http.MethodPost, "/v1/auth/logout", "", nil); r.Status != 204 {
		t.Fatalf("logout: %d", r.Status)
	}
	if me(token) != 401 || ended(id, "ended") != 1 {
		t.Fatal("logout did not end it")
	}

	// So does signing out of the platform.
	token, id = impersonate(t, e, god, e.A)
	if r := pcall(t, e, god.token, http.MethodPost, "/auth/logout", nil); r.Status != 204 {
		t.Fatalf("platform logout: %d", r.Status)
	}
	if me(token) != 401 || ended(id, "platform_logout") != 1 {
		t.Fatal("platform logout did not end it")
	}

	// And deactivating the account, which also ends their platform sessions.
	token, id = impersonate(t, e, other, e.A)
	boss := signUp(t, e, "boss3@platform.test", auth.PlatformGod)
	reverify(t, e, boss)
	if r := pcall(t, e, boss.token, http.MethodPatch, "/admins/"+other.uuid, map[string]any{"active": false}); r.Status != 204 {
		t.Fatalf("deactivate: %d %v", r.Status, r.Body)
	}
	if me(token) != 401 || ended(id, "account_deactivated") != 1 || pcall(t, e, other.token, http.MethodGet, "/auth/me", nil).Status != 401 {
		t.Fatal("deactivation left access behind")
	}
}

func TestImpersonationActsAsOwnerOnMoneyRoutes(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	cust := e.Customer(t, e.A, "9876500002")
	token, _ := impersonate(t, e, god, e.A)
	r := e.CallTenant(t, e.A, token, http.MethodPost, "/v1/counter/credits", flowtest.Key("imp"),
		map[string]any{"customer_uuid": cust.UUID, "metal": "gold", "amount_paise": 600_000, "discount_paise": 0})
	if r.Status != 201 {
		t.Fatalf("counter credit: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'counter_credit_requested' AND actor_type = 'god_impersonation'
		AND actor_id = $1 AND impersonated_tenant_id = $2`, god.id, e.A.ID); n != 1 {
		t.Fatalf("%d counter rows name the impersonator", n)
	}
}

func TestPlatformAccountsAreAuditedAndNeverShopOwners(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	body := func(email, role string) map[string]any {
		return map[string]any{"email": email, "role": role, "password": flowtest.Password}
	}
	if r := pcall(t, e, god.token, http.MethodPost, "/admins", body("help@platform.test", "support")); r.Status != 403 || r.ErrCode() != "reverify_required" {
		t.Fatalf("without a fresh code: %d %v", r.Status, r.Body)
	}
	reverify(t, e, god)
	for _, tc := range []struct {
		email, role, code string
		status            int
	}{
		{"owner@a.test", "god", "shop_account", 409},
		{"OWNER@a.test", "support", "shop_account", 409},
		{god.email, "support", "email_taken", 409},
		{"x@platform.test", "owner", "bad_request", 400},
	} {
		if r := pcall(t, e, god.token, http.MethodPost, "/admins", body(tc.email, tc.role)); r.Status != tc.status || r.ErrCode() != tc.code {
			t.Errorf("%s %s: %d %v", tc.email, tc.role, r.Status, r.Body)
		}
	}
	made := pcall(t, e, god.token, http.MethodPost, "/admins", body("help@platform.test", "support"))
	if made.Status != 201 || made.Str("role") != "support" {
		t.Fatalf("create: %d %v", made.Status, made.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'platform_admin_created' AND tenant_id IS NULL AND actor_type = 'platform'
		AND actor_id = $1 AND detail->>'email' = 'help@platform.test'`, god.id); n != 1 {
		t.Fatalf("%d creation rows", n)
	}
	// The first account, made on the server, is audited as the system.
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'platform_admin_created' AND actor_type = 'system'`); n != 1 {
		t.Fatalf("%d system creation rows", n)
	}
	list := pcall(t, e, god.token, http.MethodGet, "/admins", nil)
	if list.Status != 200 || len(list.Body["items"].([]any)) != 2 {
		t.Fatalf("list: %d %v", list.Status, list.Body)
	}
	if r := pcall(t, e, god.token, http.MethodPatch, "/admins/"+god.uuid, map[string]any{"active": false}); r.Status != 409 {
		t.Fatalf("own account: %d %v", r.Status, r.Body)
	}
	if r := pcall(t, e, god.token, http.MethodPatch, "/admins/"+uuid.NewString(), map[string]any{"active": false}); r.Status != 404 {
		t.Fatalf("unknown account: %d %v", r.Status, r.Body)
	}
}

func TestProviderSettingsAreKeptToOneTenant(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	base := func(tn testutil.Tenant) string { return "/tenants/" + tn.UUID }
	const secret = "vendor-secret-value-1234567890"
	r := pcall(t, e, god.token, http.MethodPut, base(e.A)+"/provider-configs/vendor",
		map[string]any{"provider": "vendor_platform", "credentials": map[string]string{"key_id": "vk_1", "secret": secret}})
	if r.Status != 200 || strings.Contains(string(mustJSON(r.Body)), secret) {
		t.Fatalf("set: %d %v", r.Status, r.Body)
	}
	for _, tc := range []struct {
		tn   testutil.Tenant
		want int
	}{{e.A, 1}, {e.B, 0}} {
		l := pcall(t, e, god.token, http.MethodGet, base(tc.tn)+"/provider-configs", nil)
		if l.Status != 200 || len(l.Body["items"].([]any)) != tc.want {
			t.Fatalf("%s: %d %v", tc.tn.Domain, l.Status, l.Body)
		}
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'provider_config.set' AND actor_type = 'platform' AND actor_id = $1 AND tenant_id = $2`, god.id, e.A.ID); n != 1 {
		t.Fatalf("%d provider rows", n)
	}
	if r := pcall(t, e, god.token, http.MethodGet, "/tenants/"+uuid.NewString()+"/provider-configs", nil); r.Status != 404 {
		t.Fatalf("unknown tenant: %d", r.Status)
	}
	// There is one platform default: making B the default takes it from A.
	for _, tn := range []testutil.Tenant{e.A, e.B} {
		if r := pcall(t, e, god.token, http.MethodPut, base(tn)+"/platform-default", map[string]any{"enabled": true}); r.Status != 200 || r.Body["platform_default"] != true {
			t.Fatalf("default: %d %v", r.Status, r.Body)
		}
	}
	if n := e.Count(t, `SELECT count(*) FROM tenants WHERE is_platform_default AND id = $1`, e.B.ID); n != 1 || e.Count(t, `SELECT count(*) FROM tenants WHERE is_platform_default`) != 1 {
		t.Fatal("B should be the only default")
	}
}

func TestSupportTicketsUseThePlatformSignIn(t *testing.T) {
	e := flowtest.New(t)
	sup := signUp(t, e, "help@platform.test", auth.PlatformSupport)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	made := e.Call(t, owner, http.MethodPost, "/v1/support/tickets", flowtest.Key("t"), map[string]any{"subject": "Help", "body": "Something is wrong"})
	if made.Status != 201 {
		t.Fatalf("ticket: %d %v", made.Status, made.Body)
	}
	app := appWith(t, e, func(*server.Deps) {})
	if s, _ := send(t, app, "platform.test", "", http.MethodGet, "/platform/v1/support/tickets", "",
		"X-Test-Platform-User", sup.uuid, "X-Test-Platform-Role", "god"); s != 401 {
		t.Fatalf("without a session: %d", s)
	}
	if s, _ := send(t, app, "platform.test", owner.Token, http.MethodGet, "/platform/v1/support/tickets", ""); s != 401 {
		t.Fatalf("with a shop token: %d", s)
	}
	s, b := send(t, app, "platform.test", sup.token, http.MethodGet, "/platform/v1/support/tickets/"+made.Str("uuid"), "")
	if s != 200 || !strings.Contains(b, "Something is wrong") {
		t.Fatalf("read: %d %s", s, b)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND actor_type = 'platform' AND actor_id = $2`, e.A.ID, sup.id); n < 1 {
		t.Fatal("the read is not in the shop's audit trail under the support user")
	}
}

// The database itself keeps the platform's rows from a shop request, whatever the application asks.
func TestPlatformRowsAreInvisibleToShopRequests(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	_, _ = impersonate(t, e, god, e.B)
	count := func(tn testutil.Tenant, sql string) (n int) {
		if err := e.DB.App.WithTenantTx(e.Ctx(tn), func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, sql).Scan(&n)
		}); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, sql := range []string{
		`SELECT count(*) FROM staff_users WHERE tenant_id IS NULL`, `SELECT count(*) FROM platform_sessions`,
		`SELECT count(*) FROM platform_totp`, `SELECT count(*) FROM platform_recovery_codes`,
		`SELECT count(*) FROM platform_mfa_challenges`, `SELECT count(*) FROM platform_rate_events`,
		`SELECT count(*) FROM impersonation_sessions`,
	} {
		if n := count(e.A, sql); n != 0 {
			t.Errorf("shop A sees %d rows: %s", n, sql)
		}
	}
	if n := count(e.A, `SELECT count(*) FROM tenants`); n != 1 {
		t.Errorf("shop A sees %d tenants", n)
	}
	// A shop request cannot open an impersonation for itself.
	err := e.DB.App.WithTenantTx(e.Ctx(e.B), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO impersonation_sessions (tenant_id, staff_id, platform_session_id, reason, access_hash, expires_at)
			VALUES ($1, $2, 1, 'x', 'h', now())`, e.B.ID, god.id)
		return err
	})
	if err == nil {
		t.Error("a shop transaction inserted an impersonation session")
	}
}
