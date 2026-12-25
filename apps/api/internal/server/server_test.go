package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/redis/go-redis/v9"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

const askToken = "test-token"

func mustNew(t *testing.T, d server.Deps) *fiber.App {
	app, err := server.New(d)
	if err != nil {
		panic(err)
	}
	return app
}

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

type pinger struct{ err error }

func (p pinger) Ping(context.Context) error { return p.err }

type memStore map[string]tenancy.Tenant

func (m memStore) ByDomain(_ context.Context, d string) (tenancy.Tenant, error) {
	t, ok := m[d]
	if !ok {
		return tenancy.Tenant{}, tenancy.ErrNotFound
	}
	return t, nil
}

func do(t *testing.T, app *fiber.App, method, host, path string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.Host = host
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

func unitApp(dbErr, redisErr error, withRedis bool) *fiber.App {
	store := memStore{
		"active.test":    {ID: 1, UUID: "11111111-1111-1111-1111-111111111111", Name: "Active", Status: tenancy.StatusActive},
		"suspended.test": {ID: 2, UUID: "22222222-2222-2222-2222-222222222222", Name: "Susp", Status: tenancy.StatusSuspended},
		"lapsed.test":    {ID: 3, UUID: "33333333-3333-3333-3333-333333333333", Name: "Lapsed", Status: tenancy.StatusLapsed},
	}
	d := server.Deps{Logger: quiet, DB: pinger{dbErr}, Resolver: &tenancy.Resolver{Store: store}, TLSAskToken: askToken}
	if withRedis {
		d.Redis = pinger{redisErr}
	}
	return mustNew(nil, d)
}

func TestOperationalEndpointsNeedNoTenant(t *testing.T) {
	app := unitApp(nil, nil, true)
	for _, p := range []string{"/healthz", "/readyz", "/version"} {
		code, body := do(t, app, "GET", "unknown.test", p)
		if code != 200 {
			t.Errorf("%s: %d %s", p, code, body)
		}
	}
	_, body := do(t, app, "GET", "x", "/version")
	if !strings.Contains(body, `"version"`) || !strings.Contains(body, `"commit"`) {
		t.Fatalf("version body %s", body)
	}
}

func TestReadiness(t *testing.T) {
	code, body := do(t, unitApp(errors.New("down"), nil, true), "GET", "x", "/readyz")
	if code != 503 || !strings.Contains(body, `"database":"down"`) {
		t.Fatalf("db down: %d %s", code, body)
	}
	code, body = do(t, unitApp(nil, errors.New("down"), true), "GET", "x", "/readyz")
	if code != 200 || !strings.Contains(body, `"cache":"degraded"`) {
		t.Fatalf("cache down must stay ready: %d %s", code, body)
	}
	code, body = do(t, unitApp(nil, nil, false), "GET", "x", "/readyz")
	if code != 200 || strings.Contains(body, "cache") {
		t.Fatalf("no cache: %d %s", code, body)
	}
}

func TestTenantEndpointExposesOnlyPublicFields(t *testing.T) {
	code, body := do(t, unitApp(nil, nil, false), "GET", "Active.test:8443", "/v1/tenant")
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got["uuid"] != "11111111-1111-1111-1111-111111111111" || got["name"] != "Active" || got["status"] != "active" {
		t.Fatalf("body %v", got)
	}
	if _, bad := got["id"]; bad || len(got) != 3 {
		t.Fatalf("unexpected fields: %v", got)
	}
}

func TestTenantStatusRules(t *testing.T) {
	app := unitApp(nil, nil, false)
	cases := []struct {
		method, host string
		code         int
		errCode      string
	}{
		{"GET", "unknown.test", 404, "tenant_not_found"},
		{"GET", "suspended.test", 403, "tenant_suspended"},
		{"POST", "suspended.test", 403, "tenant_suspended"},
		{"GET", "lapsed.test", 200, ""},
		{"POST", "lapsed.test", 403, "tenant_lapsed"},
	}
	for _, c := range cases {
		code, body := do(t, app, c.method, c.host, "/v1/tenant")
		if code != c.code || (c.errCode != "" && !strings.Contains(body, c.errCode)) {
			t.Errorf("%s %s: %d %s", c.method, c.host, code, body)
		}
	}
}

type failStore struct{}

func (failStore) ByDomain(context.Context, string) (tenancy.Tenant, error) {
	return tenancy.Tenant{}, errors.New("db exploded")
}

func TestResolveFailureIsUnavailableAndHidesDetail(t *testing.T) {
	app := mustNew(t, server.Deps{Logger: quiet, DB: pinger{}, Resolver: &tenancy.Resolver{Store: failStore{}}})
	code, body := do(t, app, "GET", "a.test", "/v1/tenant")
	if code != 503 || strings.Contains(body, "exploded") {
		t.Fatalf("%d %s", code, body)
	}
}

func TestUnknownRouteGivesJSONError(t *testing.T) {
	code, body := do(t, unitApp(nil, nil, false), "GET", "x", "/nope")
	if code != 404 || !strings.Contains(body, `"error"`) {
		t.Fatalf("%d %s", code, body)
	}
}

// ---- end to end with a real database, redis cache and row-level security

type e2e struct {
	app *fiber.App
	d   *testutil.DB
	mr  *miniredis.Miniredis
	a   testutil.Tenant
	b   testutil.Tenant
}

func newE2E(t *testing.T) *e2e {
	t.Helper()
	d := testutil.NewDB(t)
	mr := miniredis.RunT(t)
	rc := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = rc.Close() })
	e := &e2e{d: d, mr: mr}
	e.a = d.SeedTenant(t, "Shop A", "a.shop.test", "active")
	e.b = d.SeedTenant(t, "Shop B", "b.shop.test", "active")
	for _, p := range []string{"9000000001", "9000000002"} {
		d.SeedCustomer(t, e.a.ID, p)
	}
	d.SeedCustomer(t, e.b.ID, "9000000003")

	resolver := &tenancy.Resolver{Store: tenancy.PGStore{Pool: d.App}, Cache: tenancy.RedisCache{Client: rc}, TTL: 60e9}
	e.app = mustNew(t, server.Deps{Logger: quiet, DB: d.App, Resolver: resolver, TLSAskToken: askToken})
	// A tenant scoped route the way feature handlers will be written.
	e.app.Get("/v1/customers/count", func(c fiber.Ctx) error {
		var n int
		err := d.App.WithTenantTx(c.Context(), func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT count(*) FROM customers").Scan(&n)
		})
		if err != nil {
			return err
		}
		return c.JSON(fiber.Map{"count": n})
	})
	return e
}

func TestE2EEachDomainSeesOnlyItsOwnData(t *testing.T) {
	e := newE2E(t)
	if code, body := do(t, e.app, "GET", "a.shop.test", "/v1/customers/count"); code != 200 || !strings.Contains(body, `"count":2`) {
		t.Fatalf("A: %d %s", code, body)
	}
	if code, body := do(t, e.app, "GET", "b.shop.test", "/v1/customers/count"); code != 200 || !strings.Contains(body, `"count":1`) {
		t.Fatalf("B: %d %s", code, body)
	}
	// Second round comes from the cache and must still be correct.
	if code, body := do(t, e.app, "GET", "a.shop.test", "/v1/customers/count"); code != 200 || !strings.Contains(body, `"count":2`) {
		t.Fatalf("A cached: %d %s", code, body)
	}
	if code, _ := do(t, e.app, "GET", "evil.test", "/v1/customers/count"); code != 404 {
		t.Fatalf("unknown domain: %d", code)
	}
}

func TestE2ETenantEndpointUsesPublicUUID(t *testing.T) {
	e := newE2E(t)
	code, body := do(t, e.app, "GET", "b.shop.test", "/v1/tenant")
	if code != 200 || !strings.Contains(body, e.b.UUID) {
		t.Fatalf("%d %s", code, body)
	}
	if strings.Contains(body, `"id"`) {
		t.Fatalf("internal id in body: %s", body)
	}
}

func TestE2EStatusChangeTakesEffectAfterCacheExpiry(t *testing.T) {
	e := newE2E(t)
	if code, _ := do(t, e.app, "GET", "a.shop.test", "/v1/tenant"); code != 200 {
		t.Fatalf("before: %d", code)
	}
	if _, err := e.d.Admin.Exec(context.Background(), "UPDATE tenants SET status = 'suspended' WHERE id = $1", e.a.ID); err != nil {
		t.Fatal(err)
	}
	// Cached entry still says active until it expires.
	if code, _ := do(t, e.app, "GET", "a.shop.test", "/v1/tenant"); code != 200 {
		t.Fatalf("cached: %d", code)
	}
	e.mr.FastForward(2 * 60e9)
	if code, _ := do(t, e.app, "GET", "a.shop.test", "/v1/tenant"); code != 403 {
		t.Fatalf("after expiry: %d", code)
	}
}

func TestE2EReadinessWithRealDatabase(t *testing.T) {
	e := newE2E(t)
	if code, body := do(t, e.app, "GET", "anything.test", "/readyz"); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
}

func TestTLSAsk(t *testing.T) {
	app := unitApp(nil, nil, false)
	cases := []struct {
		path string
		code int
	}{
		{"/internal/tls/ask?token=test-token&domain=active.test", 200},
		{"/internal/tls/ask?token=test-token&domain=ACTIVE.test", 200},
		{"/internal/tls/ask?token=test-token&domain=suspended.test", 200},
		{"/internal/tls/ask?token=test-token&domain=unknown.test", 404},
		{"/internal/tls/ask?token=test-token", 400},
	}
	for _, c := range cases {
		if code, body := do(t, app, "GET", "ignored.test", c.path); code != c.code {
			t.Errorf("%s: %d %s", c.path, code, body)
		}
	}
	bad := mustNew(t, server.Deps{Logger: quiet, DB: pinger{}, Resolver: &tenancy.Resolver{Store: failStore{}}, TLSAskToken: askToken})
	if code, _ := do(t, bad, "GET", "x", "/internal/tls/ask?token=test-token&domain=a.test"); code != 503 {
		t.Fatalf("store failure: %d", code)
	}
}

func TestE2ETLSAskUsesRealDomains(t *testing.T) {
	e := newE2E(t)
	if code, _ := do(t, e.app, "GET", "x", "/internal/tls/ask?token=test-token&domain=a.shop.test"); code != 200 {
		t.Fatalf("known: %d", code)
	}
	if code, _ := do(t, e.app, "GET", "x", "/internal/tls/ask?token=test-token&domain=nope.test"); code != 404 {
		t.Fatalf("unknown: %d", code)
	}
}

func TestNewValidatesDependencies(t *testing.T) {
	good := server.Deps{Logger: quiet, DB: pinger{}, Resolver: &tenancy.Resolver{Store: memStore{}}}
	if _, err := server.New(good); err != nil {
		t.Fatalf("valid deps: %v", err)
	}
	cases := map[string]func(d *server.Deps){
		"no logger":   func(d *server.Deps) { d.Logger = nil },
		"no db":       func(d *server.Deps) { d.DB = nil },
		"no resolver": func(d *server.Deps) { d.Resolver = nil },
		"no store":    func(d *server.Deps) { d.Resolver = &tenancy.Resolver{} },
	}
	for name, mutate := range cases {
		d := good
		mutate(&d)
		app, err := server.New(d)
		if !errors.Is(err, server.ErrBadDeps) || app != nil {
			t.Errorf("%s: app=%v err=%v", name, app, err)
		}
	}
}

func TestTLSAskNeedsSecret(t *testing.T) {
	app := unitApp(nil, nil, false)
	do2 := func(path, header string) int {
		req := httptest.NewRequest("GET", path, nil)
		if header != "" {
			req.Header.Set("X-Internal-Token", header)
		}
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp.StatusCode
	}
	known := "/internal/tls/ask?domain=active.test"
	if c := do2(known, ""); c != 404 {
		t.Errorf("no secret: %d", c)
	}
	if c := do2(known+"&token=wrong", ""); c != 404 {
		t.Errorf("wrong query secret: %d", c)
	}
	if c := do2(known, "wrong"); c != 404 {
		t.Errorf("wrong header secret: %d", c)
	}
	if c := do2(known, askToken); c != 200 {
		t.Errorf("header secret: %d", c)
	}
	if c := do2(known+"&token="+askToken, ""); c != 200 {
		t.Errorf("query secret: %d", c)
	}
	// A wrong secret must not reveal whether the domain exists.
	if c := do2("/internal/tls/ask?domain=unknown.test&token=wrong", ""); c != 404 {
		t.Errorf("wrong secret unknown domain: %d", c)
	}
}

func TestTLSAskDisabledWithoutToken(t *testing.T) {
	d := server.Deps{Logger: quiet, DB: pinger{}, Resolver: &tenancy.Resolver{Store: memStore{"a.test": {ID: 1, Status: tenancy.StatusActive}}}}
	app := mustNew(t, d)
	for _, p := range []string{"/internal/tls/ask?domain=a.test", "/internal/tls/ask?domain=a.test&token="} {
		if code, _ := do(t, app, "GET", "x", p); code != 404 {
			t.Errorf("%s: %d", p, code)
		}
	}
}
