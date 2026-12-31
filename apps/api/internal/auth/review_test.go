package auth_test

import (
	"errors"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/otpdelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
)

// A request that loses a race with the same refresh token is refused, but the winner keeps its session.
func TestRefreshRaceLoserDoesNotRevokeWinner(t *testing.T) {
	e := newEnv(t, auth.Config{})
	first := e.loginCustomer(t, e.A, "9876543210")
	next, err := e.Svc.Refresh(e.ctx(e.A), first.RefreshToken, m1)
	if err != nil {
		t.Fatal(err)
	}
	e.Clock.Advance(2 * time.Second) // inside the grace
	if _, err := e.Svc.Refresh(e.ctx(e.A), first.RefreshToken, m1); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("loser: %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM auth_sessions WHERE revoked_at IS NOT NULL`); n != 0 {
		t.Fatal("session revoked by a race")
	}
	if _, err := e.Svc.Authenticate(e.ctx(e.A), next.AccessToken); err != nil {
		t.Fatalf("winner access: %v", err)
	}
	if _, err := e.Svc.Refresh(e.ctx(e.A), next.RefreshToken, m1); err != nil {
		t.Fatalf("winner refresh: %v", err)
	}
}

// After a real concurrent race the single winner must still hold a working session.
func TestConcurrentRefreshWinnerKeepsWorkingSession(t *testing.T) {
	e := newEnv(t, auth.Config{})
	tok := e.loginCustomer(t, e.A, "9876543210")
	const n = 6
	var wg sync.WaitGroup
	got := make([]auth.Tokens, n)
	errs := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got[i], errs[i] = e.Svc.Refresh(e.ctx(e.A), tok.RefreshToken, m1)
		}()
	}
	wg.Wait()
	var winner *auth.Tokens
	for i := range errs {
		if errs[i] == nil {
			if winner != nil {
				t.Fatal("two winners")
			}
			winner = &got[i]
		}
	}
	if winner == nil {
		t.Fatal("no winner")
	}
	if n := e.count(t, `SELECT count(*) FROM auth_sessions WHERE revoked_at IS NOT NULL`); n != 0 {
		t.Fatalf("%d sessions revoked by the race", n)
	}
	if _, err := e.Svc.Authenticate(e.ctx(e.A), winner.AccessToken); err != nil {
		t.Fatalf("winner access token: %v", err)
	}
	if _, err := e.Svc.Refresh(e.ctx(e.A), winner.RefreshToken, m1); err != nil {
		t.Fatalf("winner refresh token: %v", err)
	}
}

func TestNewServiceRejectsShortSecretAndMissingParts(t *testing.T) {
	pool := &db.Pool{}
	sender := &otpdelivery.Dispatcher{}
	for _, secret := range []string{"", "short", "0123456789abcdef0123456789abcde"} { // 31 bytes
		if _, err := auth.NewService(pool, sender, auth.Config{Secret: []byte(secret)}, quiet); err == nil {
			t.Errorf("secret %q accepted", secret)
		}
	}
	good := auth.Config{Secret: []byte("0123456789abcdef0123456789abcdef")}
	if _, err := auth.NewService(pool, nil, good, quiet); err == nil {
		t.Error("nil sender accepted")
	}
	if _, err := auth.NewService(nil, sender, good, quiet); err == nil {
		t.Error("nil pool accepted")
	}
	if _, err := auth.NewService(pool, sender, good, nil); err == nil {
		t.Error("nil logger accepted")
	}
	if _, err := auth.NewService(pool, sender, good, quiet); err != nil {
		t.Fatalf("valid config: %v", err)
	}
}

// guarded mounts a customer only and a staff only route behind the middleware.
func (e *env) guarded() *fiber.App {
	app := fiber.New()
	v1 := app.Group("/v1", tenancy.Middleware(&tenancy.Resolver{Store: tenancy.PGStore{Pool: e.DB.App}}, quiet), e.Svc.RequireAuth())
	v1.Get("/customer-only", e.Svc.RequireCustomer(), func(c fiber.Ctx) error { return c.SendString("ok") })
	v1.Get("/accountant-or-owner", e.Svc.RequireRole(auth.RoleAccountant, auth.RoleOwner), func(c fiber.Ctx) error { return c.SendString("ok") })
	return app
}

func guardedStatus(t *testing.T, app *fiber.App, path, token string) int {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	req.Host = "a.test"
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

func TestRequireCustomerAndRequireRole(t *testing.T) {
	e := newEnv(t, auth.Config{})
	app := e.guarded()
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	e.seedStaff(t, e.A, "c@a.test", auth.RoleCounterStaff)
	owner, _ := e.Svc.StaffLogin(e.ctx(e.A), "o@a.test", goodPassword, m1)
	counter, _ := e.Svc.StaffLogin(e.ctx(e.A), "c@a.test", goodPassword, m1)
	cust := e.loginCustomer(t, e.A, "9876543210")

	cases := []struct {
		name, path, token string
		want              int
	}{
		{"customer on customer route", "/v1/customer-only", cust.AccessToken, 200},
		{"staff on customer route", "/v1/customer-only", owner.AccessToken, 403},
		{"anonymous on customer route", "/v1/customer-only", "", 401},
		{"owner on role route", "/v1/accountant-or-owner", owner.AccessToken, 200},
		{"counter staff on role route", "/v1/accountant-or-owner", counter.AccessToken, 403},
		{"customer on role route", "/v1/accountant-or-owner", cust.AccessToken, 403},
		{"anonymous on role route", "/v1/accountant-or-owner", "", 401},
	}
	for _, c := range cases {
		if got := guardedStatus(t, app, c.path, c.token); got != c.want {
			t.Errorf("%s: %d, want %d", c.name, got, c.want)
		}
	}
}

// A failed send must not start the resend cooldown.
func TestSendFailureReleasesCooldown(t *testing.T) {
	e := newEnv(t, auth.Config{})
	e.Sender.setErr(errTest)
	if _, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543210", m1); err != nil {
		t.Fatalf("the request is accepted, delivery happens afterwards: %v", err)
	}
	e.Events.Settle(t) // the consumer uses up its attempts and fails the event
	if n := e.count(t, `SELECT count(*) FROM otp_challenges`); n != 0 {
		t.Fatalf("%d challenges kept for a code nobody received", n)
	}
	if n := e.auditCount(t, e.A, "customer_otp_send_failed"); n != 1 {
		t.Fatalf("send failed rows = %d", n)
	}
	e.Sender.setErr(nil)
	if _, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543210", m1); err != nil {
		t.Fatalf("immediate retry: %v", err)
	}
	if got := e.Sender.last(t).Phone; got != "9876543210" {
		t.Fatalf("retry delivered to %q", got)
	}
}

func TestInactiveStaffWithRightPasswordIsRefusedAndAudited(t *testing.T) {
	e := newEnv(t, auth.Config{})
	id := e.seedStaff(t, e.A, "off@a.test", auth.RoleOwner)
	if _, err := e.DB.Admin.Exec(ctxBG, `UPDATE staff_users SET active = false WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Svc.StaffLogin(e.ctx(e.A), "off@a.test", goodPassword, m1); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("got %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'staff_login_failed' AND actor_id = $1`, id); n != 1 {
		t.Fatalf("audit rows = %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM auth_sessions`); n != 0 {
		t.Fatal("session opened for inactive staff")
	}
}

// ---------------------------------------------------------------- client address behind a proxy

func (e *env) proxied(t *testing.T, proxies []string) *fiber.App {
	t.Helper()
	app, err := server.New(server.Deps{
		Logger: quiet, DB: e.DB.App, Auth: e.Svc, TrustedProxies: proxies,
		Resolver: &tenancy.Resolver{Store: tenancy.PGStore{Pool: e.DB.App}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return app
}

func loginFrom(t *testing.T, app *fiber.App, xff, email string) int {
	t.Helper()
	req := httptest.NewRequest("POST", "/v1/auth/staff/login", jsonBody(map[string]string{"email": email, "password": "wrong password!"}))
	req.Host = "a.test"
	req.Header.Set("Content-Type", "application/json")
	if xff != "" {
		req.Header.Set("X-Forwarded-For", xff)
	}
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// app.Test delivers requests from 0.0.0.0. Trusting it stands in for trusting the edge proxy.
func TestRateLimitUsesForwardedClientAddressFromTrustedProxy(t *testing.T) {
	e := newEnv(t, auth.Config{StaffFailPerIP: 2})
	app := e.proxied(t, []string{"0.0.0.0/32"})
	for i, email := range []string{"a@a.test", "b@a.test"} {
		if code := loginFrom(t, app, "203.0.113.7", email); code != 401 {
			t.Fatalf("attempt %d: %d", i, code)
		}
	}
	if code := loginFrom(t, app, "203.0.113.7", "c@a.test"); code != 429 {
		t.Fatalf("same client over the limit: %d", code)
	}
	// Another client behind the same proxy has its own budget.
	if code := loginFrom(t, app, "203.0.113.8", "d@a.test"); code != 401 {
		t.Fatalf("other client: %d", code)
	}
}

func TestForwardedHeaderIsIgnoredFromUntrustedPeers(t *testing.T) {
	e := newEnv(t, auth.Config{StaffFailPerIP: 2})
	app := e.proxied(t, []string{"10.9.9.9"}) // the test peer is not in the list
	for i, email := range []string{"a@a.test", "b@a.test"} {
		if code := loginFrom(t, app, "203.0.113."+string(rune('1'+i)), email); code != 401 {
			t.Fatalf("attempt %d: %d", i, code)
		}
	}
	// Spoofing a fresh address does not dodge the limit.
	if code := loginFrom(t, app, "198.51.100.1", "c@a.test"); code != 429 {
		t.Fatalf("spoofed header dodged the limit: %d", code)
	}
}
