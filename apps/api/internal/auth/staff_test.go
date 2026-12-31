package auth_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
)

func TestStaffLoginAllRoles(t *testing.T) {
	e := newEnv(t, auth.Config{})
	for i, role := range []string{auth.RoleOwner, auth.RoleCounterStaff, auth.RoleAccountant} {
		email := role + "@a.test"
		e.seedStaff(t, e.A, email, role)
		tok, err := e.Svc.StaffLogin(e.ctx(e.A), "  "+strings.ToUpper(email)+" ", goodPassword, auth.Meta{IP: "10.0.0.1", UserAgent: "ua"})
		if err != nil {
			t.Fatalf("%s: %v", role, err)
		}
		if tok.Subject.Type != auth.SubjectStaff || tok.Subject.Role == nil || *tok.Subject.Role != role {
			t.Fatalf("%s: subject %+v", role, tok.Subject)
		}
		if !strings.HasPrefix(tok.AccessToken, "dga_") || !strings.HasPrefix(tok.RefreshToken, "dgr_") || tok.TokenType != "Bearer" {
			t.Fatalf("token shape: %+v", tok)
		}
		p, err := e.Svc.Authenticate(e.ctx(e.A), tok.AccessToken)
		if err != nil || p.Role != role || p.Type != auth.SubjectStaff || p.SubjectUUID != tok.Subject.UUID {
			t.Fatalf("authenticate: %+v %v", p, err)
		}
		if n := e.auditCount(t, e.A, "staff_login"); n != i+1 {
			t.Fatalf("staff_login audit rows = %d, want %d", n, i+1)
		}
	}
}

func TestStaffLoginStoresNoSecrets(t *testing.T) {
	e := newEnv(t, auth.Config{})
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	tok, err := e.Svc.StaffLogin(e.ctx(e.A), "o@a.test", goodPassword, auth.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	if n := e.count(t, `SELECT count(*) FROM auth_sessions WHERE access_hash = $1 OR refresh_hash = $2`, tok.AccessToken, tok.RefreshToken); n != 0 {
		t.Fatal("plain token stored")
	}
	if n := e.count(t, `SELECT count(*) FROM auth_sessions WHERE access_hash = $1 AND refresh_hash = $2`,
		sha(tok.AccessToken), sha(tok.RefreshToken)); n != 1 {
		t.Fatal("hashed tokens not stored")
	}
	if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%' || $1 || '%'`, goodPassword); n != 0 {
		t.Fatal("password leaked into audit")
	}
}

func TestStaffLoginFailures(t *testing.T) {
	e := newEnv(t, auth.Config{})
	id := e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	e.seedStaff(t, e.A, "off@a.test", auth.RoleCounterStaff)
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE staff_users SET active = false WHERE email = 'off@a.test'`); err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, email, pw string }{
		{"wrong password", "o@a.test", "not the password"},
		{"unknown email", "nobody@a.test", goodPassword},
		{"inactive", "off@a.test", goodPassword},
		{"other tenant account", "o@b.test", goodPassword},
	}
	for i, c := range cases {
		_, err := e.Svc.StaffLogin(e.ctx(e.A), c.email, c.pw, auth.Meta{IP: "10.0.0." + string(rune('1'+i))})
		if !errors.Is(err, auth.ErrInvalidCredentials) {
			t.Errorf("%s: got %v", c.name, err)
		}
	}
	if n := e.auditCount(t, e.A, "staff_login_failed"); n != len(cases) {
		t.Fatalf("failed audit rows = %d", n)
	}
	// The failed attempt against a real account names that account.
	if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE action = 'staff_login_failed' AND actor_id = $1`, id); n != 1 {
		t.Fatalf("actor rows = %d", n)
	}
}

func TestStaffCannotLoginOnAnotherTenant(t *testing.T) {
	e := newEnv(t, auth.Config{})
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	if _, err := e.Svc.StaffLogin(e.ctx(e.B), "o@a.test", goodPassword, auth.Meta{}); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("got %v", err)
	}
	// Same email in two tenants is two accounts.
	e.seedStaff(t, e.B, "o@a.test", auth.RoleOwner)
	if _, err := e.Svc.StaffLogin(e.ctx(e.B), "o@a.test", goodPassword, auth.Meta{}); err != nil {
		t.Fatal(err)
	}
}

func TestStaffLoginRateLimitByEmail(t *testing.T) {
	e := newEnv(t, auth.Config{})
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	// Different IPs each time, so only the per-email limit can trigger.
	for i := 0; i < 5; i++ {
		_, err := e.Svc.StaffLogin(e.ctx(e.A), "o@a.test", "wrong password!", auth.Meta{IP: "10.1.0." + string(rune('1'+i))})
		if !errors.Is(err, auth.ErrInvalidCredentials) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	// Even the right password is refused while the limit holds.
	_, err := e.Svc.StaffLogin(e.ctx(e.A), "o@a.test", goodPassword, auth.Meta{IP: "10.1.0.9"})
	rl, ok := isRateLimited(err)
	if !ok || rl.RetryAfter <= 0 || rl.RetryAfter > 15*time.Minute {
		t.Fatalf("got %v", err)
	}
	if n := e.auditCount(t, e.A, "staff_login_blocked"); n != 1 {
		t.Fatalf("blocked audit rows = %d", n)
	}
	// A different account is not affected.
	e.seedStaff(t, e.A, "x@a.test", auth.RoleAccountant)
	if _, err := e.Svc.StaffLogin(e.ctx(e.A), "x@a.test", goodPassword, auth.Meta{IP: "10.1.0.9"}); err != nil {
		t.Fatal(err)
	}
	// The window slides: after it passes the owner can sign in again.
	e.Clock.Advance(16 * time.Minute)
	if _, err := e.Svc.StaffLogin(e.ctx(e.A), "o@a.test", goodPassword, auth.Meta{IP: "10.1.0.9"}); err != nil {
		t.Fatalf("after window: %v", err)
	}
}

func TestStaffLoginRateLimitByIP(t *testing.T) {
	e := newEnv(t, auth.Config{StaffFailPerIP: 3})
	for i := 0; i < 3; i++ {
		// A different email each time, so only the per-IP limit can trigger.
		_, _ = e.Svc.StaffLogin(e.ctx(e.A), "u"+string(rune('a'+i))+"@a.test", "wrong password!", auth.Meta{IP: "10.2.0.1"})
	}
	_, err := e.Svc.StaffLogin(e.ctx(e.A), "fresh@a.test", "wrong password!", auth.Meta{IP: "10.2.0.1"})
	if _, ok := isRateLimited(err); !ok {
		t.Fatalf("got %v", err)
	}
	// Another tenant has its own counters even for the same IP.
	e.seedStaff(t, e.B, "o@b.test", auth.RoleOwner)
	if _, err := e.Svc.StaffLogin(e.ctx(e.B), "o@b.test", goodPassword, auth.Meta{IP: "10.2.0.1"}); err != nil {
		t.Fatalf("other tenant: %v", err)
	}
}

func TestDeactivatedStaffLosesAccessAtOnce(t *testing.T) {
	e := newEnv(t, auth.Config{})
	id := e.seedStaff(t, e.A, "c@a.test", auth.RoleCounterStaff)
	tok, err := e.Svc.StaffLogin(e.ctx(e.A), "c@a.test", goodPassword, auth.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE staff_users SET active = false WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Svc.Authenticate(e.ctx(e.A), tok.AccessToken); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("authenticate: %v", err)
	}
	if _, err := e.Svc.Refresh(e.ctx(e.A), tok.RefreshToken, auth.Meta{}); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("refresh: %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM auth_sessions WHERE staff_id = $1 AND revoked_at IS NOT NULL AND revoke_reason = 'subject_inactive'`, id); n != 1 {
		t.Fatal("session not revoked")
	}
}

func TestPlatformUsersCannotUseTenantLogin(t *testing.T) {
	e := newEnv(t, auth.Config{})
	h, _ := auth.HashPassword(goodPassword)
	if _, err := e.DB.Admin.Exec(context.Background(),
		`INSERT INTO staff_users (tenant_id, email, platform_role, password_hash) VALUES (NULL, 'god@platform.test', 'god', $1)`, h); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Svc.StaffLogin(e.ctx(e.A), "god@platform.test", goodPassword, auth.Meta{}); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("got %v", err)
	}
}
