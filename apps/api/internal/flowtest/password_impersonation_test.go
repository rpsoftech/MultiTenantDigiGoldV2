package flowtest_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
)

// A platform admin acting as a shop owner has no password there, so the own password route is not theirs to use.
func TestImpersonationCannotChangeAPassword(t *testing.T) {
	e := flowtest.New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	token, _ := impersonate(t, e, god, e.A)

	// One number that changes when any password changes.
	passwords := func() int {
		return e.Count(t, `SELECT ('x' || substr(md5(string_agg(password_hash, ',' ORDER BY id)), 1, 8))::bit(32)::int FROM staff_users`)
	}
	open := func() int { return e.Count(t, `SELECT count(*) FROM auth_sessions WHERE revoked_at IS NULL`) }
	before, sessions := passwords(), open()

	const next = "a different passphrase"
	r := e.CallTenant(t, e.A, token, http.MethodPost, "/v1/auth/staff/password", "",
		map[string]any{"current_password": flowtest.Password, "new_password": next})
	if r.Status != 403 || r.ErrCode() != "forbidden" {
		t.Fatalf("impersonation changed a password: %d %v", r.Status, r.Body)
	}
	// The service refuses too, however it is reached.
	p, err := e.Auth.Authenticate(e.Ctx(e.A), token)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Auth.ChangeOwnPassword(e.Ctx(e.A), p, flowtest.Password, next, auth.Meta{IP: "10.9.0.2"}); !errors.Is(err, auth.ErrForbidden) {
		t.Fatalf("service: %v", err)
	}
	if passwords() != before {
		t.Fatal("a password changed")
	}
	if open() != sessions {
		t.Fatal("a session ended")
	}
	if me := e.Call(t, owner, http.MethodGet, "/v1/auth/me", "", nil); me.Status != 200 {
		t.Fatalf("the owner was signed out: %d", me.Status)
	}
}
