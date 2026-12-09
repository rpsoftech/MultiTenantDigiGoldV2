package auth_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

func TestRefreshRotatesTokens(t *testing.T) {
	e := newEnv(t, auth.Config{})
	first := e.loginCustomer(t, e.A, "9876543210")
	e.Clock.Advance(time.Minute)
	next, err := e.Svc.Refresh(e.ctx(e.A), first.RefreshToken, m1)
	if err != nil {
		t.Fatal(err)
	}
	if next.AccessToken == first.AccessToken || next.RefreshToken == first.RefreshToken {
		t.Fatal("tokens were not rotated")
	}
	if next.Subject.UUID != first.Subject.UUID {
		t.Fatalf("subject changed: %+v", next.Subject)
	}
	// The old access token died with the rotation, the new one works.
	if _, err := e.Svc.Authenticate(e.ctx(e.A), first.AccessToken); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("old access: %v", err)
	}
	if _, err := e.Svc.Authenticate(e.ctx(e.A), next.AccessToken); err != nil {
		t.Fatalf("new access: %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM auth_sessions`); n != 1 {
		t.Fatalf("sessions = %d, want 1 (same session, rotated)", n)
	}
}

func TestRefreshReuseRevokesTheSession(t *testing.T) {
	e := newEnv(t, auth.Config{})
	first := e.loginCustomer(t, e.A, "9876543210")
	next, err := e.Svc.Refresh(e.ctx(e.A), first.RefreshToken, m1)
	if err != nil {
		t.Fatal(err)
	}
	// An attacker replays the stolen first token, after the short grace for racing requests is over.
	e.Clock.Advance(11 * time.Second)
	if _, err := e.Svc.Refresh(e.ctx(e.A), first.RefreshToken, m1); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("replay: %v", err)
	}
	// Everything of that session is dead, including the legitimate newest tokens.
	if _, err := e.Svc.Authenticate(e.ctx(e.A), next.AccessToken); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("access after reuse: %v", err)
	}
	if _, err := e.Svc.Refresh(e.ctx(e.A), next.RefreshToken, m1); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("refresh after reuse: %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM auth_sessions WHERE revoke_reason = 'refresh_reuse'`); n != 1 {
		t.Fatal("session not marked revoked for reuse")
	}
	if n := e.auditCount(t, e.A, "session_revoked"); n != 1 {
		t.Fatalf("session_revoked rows = %d", n)
	}
}

func TestRefreshRejectsBadAndExpiredTokens(t *testing.T) {
	e := newEnv(t, auth.Config{})
	tok := e.loginCustomer(t, e.A, "9876543210")
	for _, bad := range []string{"", "garbage", "dgr_unknown", tok.AccessToken} {
		if _, err := e.Svc.Refresh(e.ctx(e.A), bad, m1); !errors.Is(err, auth.ErrUnauthorized) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	e.Clock.Advance(31 * 24 * time.Hour)
	if _, err := e.Svc.Refresh(e.ctx(e.A), tok.RefreshToken, m1); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("expired refresh: %v", err)
	}
}

func TestStaffRefreshLivesShorterThanCustomer(t *testing.T) {
	e := newEnv(t, auth.Config{})
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	staff, err := e.Svc.StaffLogin(e.ctx(e.A), "o@a.test", goodPassword, m1)
	if err != nil {
		t.Fatal(err)
	}
	cust := e.loginCustomer(t, e.A, "9876543210")
	if !staff.RefreshExpiresAt.Before(cust.RefreshExpiresAt) {
		t.Fatalf("staff %v customer %v", staff.RefreshExpiresAt, cust.RefreshExpiresAt)
	}
	e.Clock.Advance(8 * 24 * time.Hour)
	if _, err := e.Svc.Refresh(e.ctx(e.A), staff.RefreshToken, m1); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("staff refresh after 8 days: %v", err)
	}
	if _, err := e.Svc.Refresh(e.ctx(e.A), cust.RefreshToken, m1); err != nil {
		t.Fatalf("customer refresh after 8 days: %v", err)
	}
}

func TestAccessTokenExpires(t *testing.T) {
	e := newEnv(t, auth.Config{})
	tok := e.loginCustomer(t, e.A, "9876543210")
	e.Clock.Advance(14 * time.Minute)
	if _, err := e.Svc.Authenticate(e.ctx(e.A), tok.AccessToken); err != nil {
		t.Fatalf("still valid: %v", err)
	}
	e.Clock.Advance(2 * time.Minute)
	if _, err := e.Svc.Authenticate(e.ctx(e.A), tok.AccessToken); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("expired: %v", err)
	}
	// An expired access token is replaced through refresh.
	if _, err := e.Svc.Refresh(e.ctx(e.A), tok.RefreshToken, m1); err != nil {
		t.Fatal(err)
	}
}

func TestConcurrentRefreshAllowsExactlyOne(t *testing.T) {
	e := newEnv(t, auth.Config{})
	tok := e.loginCustomer(t, e.A, "9876543210")
	const n = 6
	var wg sync.WaitGroup
	results := make([]error, n)
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, results[i] = e.Svc.Refresh(e.ctx(e.A), tok.RefreshToken, m1)
		}()
	}
	wg.Wait()
	ok := 0
	for _, err := range results {
		if err == nil {
			ok++
		} else if !errors.Is(err, auth.ErrUnauthorized) {
			t.Fatalf("unexpected error %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d refreshes succeeded, want exactly 1", ok)
	}
}

func TestLogoutRevokesOnlyThatSession(t *testing.T) {
	e := newEnv(t, auth.Config{})
	one := e.loginCustomer(t, e.A, "9876543210")
	e.Clock.Advance(time.Minute)
	two := e.loginCustomer(t, e.A, "9876543210")
	p, _ := e.Svc.Authenticate(e.ctx(e.A), one.AccessToken)
	if err := e.Svc.Logout(e.ctx(e.A), p, m1); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Svc.Authenticate(e.ctx(e.A), one.AccessToken); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("logged out access: %v", err)
	}
	if _, err := e.Svc.Refresh(e.ctx(e.A), one.RefreshToken, m1); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("logged out refresh: %v", err)
	}
	if _, err := e.Svc.Authenticate(e.ctx(e.A), two.AccessToken); err != nil {
		t.Fatalf("other session: %v", err)
	}
	if n := e.auditCount(t, e.A, "logout"); n != 1 {
		t.Fatalf("logout rows = %d", n)
	}
}

func TestLogoutAllRevokesEverySessionOfTheSubject(t *testing.T) {
	e := newEnv(t, auth.Config{})
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	var staff []auth.Tokens
	for i := 0; i < 3; i++ {
		e.Clock.Advance(time.Second)
		tk, err := e.Svc.StaffLogin(e.ctx(e.A), "o@a.test", goodPassword, m1)
		if err != nil {
			t.Fatal(err)
		}
		staff = append(staff, tk)
	}
	cust := e.loginCustomer(t, e.A, "9876543210")
	p, _ := e.Svc.Authenticate(e.ctx(e.A), staff[0].AccessToken)
	if err := e.Svc.LogoutAll(e.ctx(e.A), p, m1); err != nil {
		t.Fatal(err)
	}
	for i, tk := range staff {
		if _, err := e.Svc.Authenticate(e.ctx(e.A), tk.AccessToken); !errors.Is(err, auth.ErrUnauthorized) {
			t.Errorf("staff session %d still valid: %v", i, err)
		}
	}
	if _, err := e.Svc.Authenticate(e.ctx(e.A), cust.AccessToken); err != nil {
		t.Fatalf("customer session must survive: %v", err)
	}
	if n := e.auditCount(t, e.A, "logout_all"); n != 1 {
		t.Fatalf("logout_all rows = %d", n)
	}
}

func TestOwnerCanRevokeAnySessionOthersCannot(t *testing.T) {
	e := newEnv(t, auth.Config{})
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	e.seedStaff(t, e.A, "c@a.test", auth.RoleCounterStaff)
	e.seedStaff(t, e.B, "o@b.test", auth.RoleOwner)
	ownerTok, _ := e.Svc.StaffLogin(e.ctx(e.A), "o@a.test", goodPassword, m1)
	counterTok, _ := e.Svc.StaffLogin(e.ctx(e.A), "c@a.test", goodPassword, m1)
	otherOwnerTok, _ := e.Svc.StaffLogin(e.ctx(e.B), "o@b.test", goodPassword, m1)
	cust := e.loginCustomer(t, e.A, "9876543210")

	owner, _ := e.Svc.Authenticate(e.ctx(e.A), ownerTok.AccessToken)
	counter, _ := e.Svc.Authenticate(e.ctx(e.A), counterTok.AccessToken)
	custP, _ := e.Svc.Authenticate(e.ctx(e.A), cust.AccessToken)
	otherOwner, _ := e.Svc.Authenticate(e.ctx(e.B), otherOwnerTok.AccessToken)

	for name, p := range map[string]auth.Principal{"counter": counter, "customer": custP} {
		if err := e.Svc.RevokeSession(e.ctx(e.A), p, owner.SessionUUID, m1); !errors.Is(err, auth.ErrForbidden) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// An owner of another tenant cannot see or revoke it.
	if err := e.Svc.RevokeSession(e.ctx(e.B), otherOwner, counter.SessionUUID, m1); !errors.Is(err, auth.ErrNotFound) {
		t.Fatalf("cross tenant: %v", err)
	}
	if _, err := e.Svc.Authenticate(e.ctx(e.A), counterTok.AccessToken); err != nil {
		t.Fatalf("counter session must survive: %v", err)
	}
	if err := e.Svc.RevokeSession(e.ctx(e.A), owner, counter.SessionUUID, m1); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Svc.Authenticate(e.ctx(e.A), counterTok.AccessToken); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("revoked: %v", err)
	}
	if err := e.Svc.RevokeSession(e.ctx(e.A), owner, cust.Subject.UUID, m1); !errors.Is(err, auth.ErrNotFound) {
		t.Fatalf("unknown session uuid: %v", err)
	}
	if n := e.auditCount(t, e.A, "session_revoked"); n != 1 {
		t.Fatalf("session_revoked rows = %d", n)
	}
}

// ---------------------------------------------------------------- row-level security and audit

func TestAuthTablesAreTenantIsolated(t *testing.T) {
	e := newEnv(t, auth.Config{})
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	e.seedStaff(t, e.B, "o@b.test", auth.RoleOwner)
	e.loginCustomer(t, e.A, "9876543210")
	_, _ = e.Svc.StaffLogin(e.ctx(e.A), "o@a.test", "wrong password!", m1)
	_, _ = e.Svc.StaffLogin(e.ctx(e.A), "o@a.test", goodPassword, m1)

	countAs := func(ctx context.Context, table string) int {
		var n int
		err := e.DB.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n)
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, table := range []string{"auth_sessions", "otp_challenges", "auth_rate_events", "audit_logs"} {
		if countAs(e.ctx(e.A), table) == 0 {
			t.Errorf("%s: tenant A sees nothing", table)
		}
		if n := countAs(e.ctx(e.B), table); n != 0 {
			t.Errorf("%s: tenant B sees %d rows of tenant A", table, n)
		}
		if n := countAs(db.WithTenantID(ctxBG, 999999), table); n != 0 {
			t.Errorf("%s: unknown tenant sees %d rows", table, n)
		}
	}
	if n := countAs(e.ctx(e.A), "staff_users"); n != 1 {
		t.Errorf("tenant A sees %d staff users, want 1", n)
	}
	if n := countAs(e.ctx(e.B), "staff_users"); n != 1 {
		t.Errorf("tenant B sees %d staff users, want 1", n)
	}
	// With no tenant at all the tables are empty rather than erroring.
	for _, table := range []string{"auth_sessions", "otp_challenges", "auth_rate_events", "audit_logs", "staff_users"} {
		var n int
		err := e.DB.App.WithTx(ctxBG, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n)
		})
		if err != nil || n != 0 {
			t.Errorf("%s without tenant: %d %v", table, n, err)
		}
	}
}

func TestTenantCannotWriteRowsForAnotherTenant(t *testing.T) {
	e := newEnv(t, auth.Config{})
	err := e.DB.App.WithTenantTx(e.ctx(e.A), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO audit_logs (tenant_id, actor_type, action) VALUES ($1, 'system', 'forged')`, e.B.ID)
		return err
	})
	if err == nil {
		t.Fatal("cross tenant audit insert succeeded")
	}
	err = e.DB.App.WithTenantTx(e.ctx(e.A), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO auth_rate_events (tenant_id, bucket, key) VALUES ($1, 'x', 'y')`, e.B.ID)
		return err
	})
	if err == nil {
		t.Fatal("cross tenant rate event insert succeeded")
	}
}

func TestAuditLogIsAppendOnlyForTheAppRole(t *testing.T) {
	e := newEnv(t, auth.Config{})
	e.loginCustomer(t, e.A, "9876543210")
	for _, stmt := range []string{`UPDATE audit_logs SET action = 'x'`, `DELETE FROM audit_logs`} {
		err := e.DB.App.WithTenantTx(e.ctx(e.A), func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, stmt)
			return err
		})
		if err == nil {
			t.Errorf("%q was allowed", stmt)
		}
	}
	if e.count(t, `SELECT count(*) FROM audit_logs`) == 0 {
		t.Fatal("audit rows vanished")
	}
}

func TestRateEventsAreTrimmed(t *testing.T) {
	e := newEnv(t, auth.Config{})
	for i := 0; i < 3; i++ {
		_, _ = e.Svc.StaffLogin(e.ctx(e.A), "x@a.test", "wrong password!", m1)
	}
	e.Clock.Advance(20 * time.Minute)
	_, _ = e.Svc.StaffLogin(e.ctx(e.A), "x@a.test", "wrong password!", m1)
	if n := e.count(t, `SELECT count(*) FROM auth_rate_events WHERE bucket = 'staff_fail_email'`); n != 1 {
		t.Fatalf("old events kept: %d rows", n)
	}
}
