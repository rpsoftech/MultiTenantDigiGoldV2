package auth_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

const (
	nextPassword = "a much better passphrase"
	passwordPath = "/v1/auth/staff/password"
)

func (e *env) staffSession(t *testing.T, tn testutil.Tenant, email string) auth.Tokens {
	t.Helper()
	tok, err := e.Svc.StaffLogin(e.ctx(tn), email, goodPassword, m2)
	if err != nil || tok.AccessToken == "" {
		t.Fatalf("sign in: %v %+v", err, tok)
	}
	return tok
}

func (e *env) change(t *testing.T, host, bearer, current, next string) (int, string, string) {
	t.Helper()
	status, retry, body := e.call(t, "POST", host, passwordPath, bearer,
		map[string]string{"current_password": current, "new_password": next})
	code := ""
	if m, ok := body["error"].(map[string]any); ok {
		code, _ = m["code"].(string)
	}
	return status, code, retry
}

func (e *env) passwordHash(t *testing.T, id int64) string {
	t.Helper()
	var h string
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT password_hash FROM staff_users WHERE id = $1`, id).Scan(&h); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestStaffChangesOwnPasswordAndOtherSessionsEnd(t *testing.T) {
	e := newEnv(t, auth.Config{})
	id := e.seedStaff(t, e.A, "c@a.test", "counter_staff")
	e.seedStaff(t, e.A, "other@a.test", "accountant")
	mine := e.staffSession(t, e.A, "c@a.test")
	elsewhere := e.staffSession(t, e.A, "c@a.test")
	colleague := e.staffSession(t, e.A, "other@a.test")

	if status, code, _ := e.change(t, "a.test", mine.AccessToken, goodPassword, nextPassword); status != 204 {
		t.Fatalf("change: %d %s", status, code)
	}

	ctx := e.ctx(e.A)
	if _, err := e.Svc.Authenticate(ctx, mine.AccessToken); err != nil {
		t.Fatalf("the session that changed the password must stay: %v", err)
	}
	if _, err := e.Svc.Refresh(ctx, mine.RefreshToken, m2); err != nil {
		t.Fatalf("own refresh: %v", err)
	}
	if _, err := e.Svc.Authenticate(ctx, elsewhere.AccessToken); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("another session still works: %v", err)
	}
	if _, err := e.Svc.Refresh(ctx, elsewhere.RefreshToken, m2); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("another session still refreshes: %v", err)
	}
	if _, err := e.Svc.Authenticate(ctx, colleague.AccessToken); err != nil {
		t.Fatalf("a colleague was signed out: %v", err)
	}
	if _, err := e.Svc.StaffLogin(ctx, "c@a.test", goodPassword, m2); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("the old password still signs in: %v", err)
	}
	if _, err := e.Svc.StaffLogin(ctx, "c@a.test", nextPassword, m2); err != nil {
		t.Fatalf("new password: %v", err)
	}
	if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND action = 'staff_password_changed' AND actor_id = $2
		AND detail = '{"sessions": 1}'::jsonb`, e.A.ID, id); n != 1 {
		t.Fatalf("audit rows: %d", n)
	}
	if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%' || $1 || '%' OR detail::text LIKE '%' || $2 || '%'`,
		goodPassword, nextPassword); n != 0 {
		t.Fatal("a password reached the audit log")
	}
}

func TestPasswordChangeEndsHalfFinishedSignIns(t *testing.T) {
	e := mfaEnv(t, nil)
	e.seedStaff(t, e.A, "o@a.test", "owner")
	secret, _ := enrolled(t, e, e.A, "o@a.test")
	ctx := e.ctx(e.A)
	e.Clock.Advance(30 * time.Second)
	first, err := e.Svc.StaffLogin(ctx, "o@a.test", goodPassword, m2)
	if err != nil {
		t.Fatal(err)
	}
	mine, err := e.Svc.VerifyStaffMFA(ctx, first.MFA.Token, auth.TOTPCode(secret, e.Clock.Now()), "", m2)
	if err != nil {
		t.Fatal(err)
	}
	// Someone with the old password is waiting at the second step.
	pending, err := e.Svc.StaffLogin(ctx, "o@a.test", goodPassword, m2)
	if err != nil {
		t.Fatal(err)
	}
	if status, code, _ := e.change(t, "a.test", mine.AccessToken, goodPassword, nextPassword); status != 204 {
		t.Fatalf("change: %d %s", status, code)
	}
	e.Clock.Advance(30 * time.Second)
	if _, err := e.Svc.VerifyStaffMFA(ctx, pending.MFA.Token, auth.TOTPCode(secret, e.Clock.Now()), "", m2); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("a sign in started with the old password finished: %v", err)
	}
}

func TestPasswordChangeRefusals(t *testing.T) {
	e := newEnv(t, auth.Config{})
	id := e.seedStaff(t, e.A, "c@a.test", "counter_staff")
	mine := e.staffSession(t, e.A, "c@a.test")
	elsewhere := e.staffSession(t, e.A, "c@a.test")
	before := e.passwordHash(t, id)

	for _, c := range []struct {
		name, current, next, code string
		status                    int
	}{
		{"wrong current", "not the password", nextPassword, "wrong_password", 400},
		{"weak new", goodPassword, "short", "weak_password", 400},
		{"same as before", goodPassword, goodPassword, "same_password", 400},
		{"no current", "", nextPassword, "bad_request", 400},
		{"no new", goodPassword, "", "bad_request", 400},
	} {
		if status, code, _ := e.change(t, "a.test", mine.AccessToken, c.current, c.next); status != c.status || code != c.code {
			t.Errorf("%s: %d %s", c.name, status, code)
		}
	}
	if status, _, _ := e.change(t, "a.test", "", goodPassword, nextPassword); status != 401 {
		t.Errorf("signed out: %d", status)
	}
	customer := e.loginCustomer(t, e.A, "9812345678")
	if status, code, _ := e.change(t, "a.test", customer.AccessToken, goodPassword, nextPassword); status != 403 {
		t.Errorf("customer: %d %s", status, code)
	}
	if e.passwordHash(t, id) != before {
		t.Fatal("a refused change replaced the password")
	}
	if _, err := e.Svc.Authenticate(e.ctx(e.A), elsewhere.AccessToken); err != nil {
		t.Fatalf("a refused change signed a session out: %v", err)
	}
	if n := e.auditCount(t, e.A, "staff_password_change_failed"); n != 1 {
		t.Fatalf("failed attempts audited: %d", n)
	}
}

func TestWrongCurrentPasswordsAreRateLimited(t *testing.T) {
	e := newEnv(t, auth.Config{StaffFailPerEmail: 3})
	id := e.seedStaff(t, e.A, "c@a.test", "counter_staff")
	mine := e.staffSession(t, e.A, "c@a.test")
	before := e.passwordHash(t, id)
	for i := range 3 {
		if status, code, _ := e.change(t, "a.test", mine.AccessToken, "not the password", nextPassword); code != "wrong_password" {
			t.Fatalf("try %d: %d %s", i, status, code)
		}
	}
	status, code, retry := e.change(t, "a.test", mine.AccessToken, goodPassword, nextPassword)
	if status != 429 || code != "rate_limited" || retry == "" {
		t.Fatalf("want a limit, got %d %s %q", status, code, retry)
	}
	if e.passwordHash(t, id) != before {
		t.Fatal("a limited call changed the password")
	}
	if n := e.auditCount(t, e.A, "staff_password_change_blocked"); n != 1 {
		t.Fatalf("blocked audited: %d", n)
	}
	// The limit is checked before the new password is looked at or hashed.
	if status, code, _ := e.change(t, "a.test", mine.AccessToken, goodPassword, "short"); status != 429 {
		t.Fatalf("a limited call reached the new password: %d %s", status, code)
	}
	e.Clock.Advance(auth.DefaultConfig().RateWindow + 1)
	fresh := e.staffSession(t, e.A, "c@a.test")
	if status, code, _ := e.change(t, "a.test", fresh.AccessToken, goodPassword, nextPassword); status != 204 {
		t.Fatalf("after the window: %d %s", status, code)
	}
}

func TestPasswordChangeStaysInItsShop(t *testing.T) {
	e := newEnv(t, auth.Config{})
	// The same email and password in two shops are two accounts.
	e.seedStaff(t, e.A, "c@shop.test", "counter_staff")
	idB := e.seedStaff(t, e.B, "c@shop.test", "counter_staff")
	a := e.staffSession(t, e.A, "c@shop.test")
	b := e.staffSession(t, e.B, "c@shop.test")
	before := e.passwordHash(t, idB)

	if status, _, _ := e.change(t, "b.test", a.AccessToken, goodPassword, nextPassword); status != 401 {
		t.Fatalf("a token of shop A worked at shop B: %d", status)
	}
	if status, code, _ := e.change(t, "a.test", a.AccessToken, goodPassword, nextPassword); status != 204 {
		t.Fatalf("change: %d %s", status, code)
	}
	if e.passwordHash(t, idB) != before {
		t.Fatal("the other shop's password changed")
	}
	if _, err := e.Svc.Authenticate(e.ctx(e.B), b.AccessToken); err != nil {
		t.Fatalf("the other shop's session ended: %v", err)
	}
	if n := e.auditCount(t, e.B, "staff_password_changed"); n != 0 {
		t.Fatalf("audit in the other shop: %d", n)
	}
}

// A sign in that is checking the old password while it is being replaced must not open a session.
func TestSignInWaitsForAPasswordChange(t *testing.T) {
	e := newEnv(t, auth.Config{})
	id := e.seedStaff(t, e.A, "c@a.test", "counter_staff")
	hash, err := auth.HashPassword(nextPassword)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	tx, err := e.DB.Admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `UPDATE staff_users SET password_hash = $1 WHERE id = $2`, hash, id); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.Svc.StaffLogin(e.ctx(e.A), "c@a.test", goodPassword, m2)
		done <- err
	}()
	select {
	case err := <-done:
		t.Fatalf("the sign in did not wait for the change: %v", err)
	case <-time.After(time.Second):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("signed in with the replaced password: %v", err)
	}
}
