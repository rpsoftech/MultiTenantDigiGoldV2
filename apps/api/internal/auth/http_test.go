package auth_test

import (
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
)

func str(m map[string]any, k string) string { s, _ := m[k].(string); return s }

func errCode(m map[string]any) string {
	e, _ := m["error"].(map[string]any)
	return str(e, "code")
}

func TestHTTPStaffFlow(t *testing.T) {
	e := newEnv(t, auth.Config{})
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)

	code, _, body := e.call(t, "POST", "a.test", "/v1/auth/staff/login", "", map[string]string{"email": "o@a.test", "password": goodPassword})
	if code != 200 {
		t.Fatalf("login: %d %v", code, body)
	}
	access, refresh := str(body, "access_token"), str(body, "refresh_token")
	sub, _ := body["subject"].(map[string]any)
	if str(sub, "type") != "staff" || str(sub, "role") != "owner" || str(sub, "uuid") == "" {
		t.Fatalf("subject: %v", sub)
	}

	if code, _, b := e.call(t, "GET", "a.test", "/v1/auth/me", access, nil); code != 200 {
		t.Fatalf("me: %d %v", code, b)
	}
	code, _, rb := e.call(t, "POST", "a.test", "/v1/auth/refresh", "", map[string]string{"refresh_token": refresh})
	if code != 200 || str(rb, "access_token") == access {
		t.Fatalf("refresh: %d %v", code, rb)
	}
	// The old access token is gone after rotation.
	if code, _, _ := e.call(t, "GET", "a.test", "/v1/auth/me", access, nil); code != 401 {
		t.Fatalf("old access: %d", code)
	}
	access = str(rb, "access_token")
	if code, _, _ := e.call(t, "POST", "a.test", "/v1/auth/logout", access, nil); code != 204 {
		t.Fatalf("logout: %d", code)
	}
	if code, _, _ := e.call(t, "GET", "a.test", "/v1/auth/me", access, nil); code != 401 {
		t.Fatalf("after logout: %d", code)
	}
}

func TestHTTPCustomerFlow(t *testing.T) {
	e := newEnv(t, auth.Config{})
	code, _, b := e.call(t, "POST", "a.test", "/v1/auth/customer/otp/request", "", map[string]string{"phone": "9876543210"})
	if code != 202 || b["expires_in_seconds"] != float64(300) {
		t.Fatalf("request: %d %v", code, b)
	}
	if _, ok := b["otp"]; ok {
		t.Fatal("response leaks the code")
	}
	code, _, b = e.call(t, "POST", "a.test", "/v1/auth/customer/otp/verify", "", map[string]string{"phone": "9876543210", "otp": e.Sender.last(t).OTP})
	if code != 200 || str(b, "access_token") == "" || b["is_new_customer"] != true {
		t.Fatalf("verify: %d %v", code, b)
	}
	access := str(b, "access_token")
	if code, _, me := e.call(t, "GET", "a.test", "/v1/auth/me", access, nil); code != 200 {
		t.Fatalf("me: %d %v", code, me)
	}
	// Another tenant's host does not accept it.
	if code, _, _ := e.call(t, "GET", "b.test", "/v1/auth/me", access, nil); code != 401 {
		t.Fatalf("cross tenant me: %d", code)
	}
	if code, _, _ := e.call(t, "POST", "a.test", "/v1/auth/logout-all", access, nil); code != 204 {
		t.Fatalf("logout-all: %d", code)
	}
	if code, _, _ := e.call(t, "GET", "a.test", "/v1/auth/me", access, nil); code != 401 {
		t.Fatalf("after logout-all: %d", code)
	}
}

func TestHTTPErrors(t *testing.T) {
	e := newEnv(t, auth.Config{})
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)

	cases := []struct {
		name, path string
		body       any
		want       int
		code       string
	}{
		{"login wrong password", "/v1/auth/staff/login", map[string]string{"email": "o@a.test", "password": "wrong password!"}, 401, "invalid_credentials"},
		{"login empty", "/v1/auth/staff/login", map[string]string{}, 400, "bad_request"},
		{"otp bad phone", "/v1/auth/customer/otp/request", map[string]string{"phone": "123"}, 400, "invalid_phone"},
		{"otp verify no code", "/v1/auth/customer/otp/verify", map[string]string{"phone": "9876543210"}, 400, "bad_request"},
		{"otp verify wrong", "/v1/auth/customer/otp/verify", map[string]string{"phone": "9876543210", "otp": "123456"}, 401, "invalid_otp"},
		{"refresh bad", "/v1/auth/refresh", map[string]string{"refresh_token": "dgr_nope"}, 401, "unauthorized"},
		{"refresh empty", "/v1/auth/refresh", map[string]string{}, 400, "bad_request"},
	}
	for _, c := range cases {
		code, _, b := e.call(t, "POST", "a.test", c.path, "", c.body)
		if code != c.want || errCode(b) != c.code {
			t.Errorf("%s: %d %v, want %d %s", c.name, code, b, c.want, c.code)
		}
	}
	for _, path := range []string{"/v1/auth/me"} {
		if code, _, _ := e.call(t, "GET", "a.test", path, "", nil); code != 401 {
			t.Errorf("%s without token: %d", path, code)
		}
		if code, _, _ := e.call(t, "GET", "a.test", path, "dga_bogus", nil); code != 401 {
			t.Errorf("%s bogus token: %d", path, code)
		}
	}
	if code, _, _ := e.call(t, "POST", "a.test", "/v1/auth/logout", "", nil); code != 401 {
		t.Fatalf("logout without token: %d", code)
	}
	if code, _, _ := e.call(t, "POST", "unknown.test", "/v1/auth/staff/login", "", map[string]string{"email": "a@b.c", "password": "x"}); code != 404 {
		t.Fatalf("unknown host: %d", code)
	}
}

func TestHTTPRateLimitSendsRetryAfter(t *testing.T) {
	e := newEnv(t, auth.Config{})
	for i := 0; i < 5; i++ {
		e.call(t, "POST", "a.test", "/v1/auth/staff/login", "", map[string]string{"email": "o@a.test", "password": "wrong password!"})
	}
	code, retry, b := e.call(t, "POST", "a.test", "/v1/auth/staff/login", "", map[string]string{"email": "o@a.test", "password": "wrong password!"})
	if code != 429 || errCode(b) != "rate_limited" || retry == "" || retry == "0" {
		t.Fatalf("got %d %q %v", code, retry, b)
	}
}

func TestHTTPOTPSendFailureIs502(t *testing.T) {
	e := newEnv(t, auth.Config{})
	e.Events.Redis.Close() // the code cannot be held, so it cannot be delivered
	code, _, b := e.call(t, "POST", "a.test", "/v1/auth/customer/otp/request", "", map[string]string{"phone": "9876543210"})
	if code != 502 || errCode(b) != "otp_send_failed" {
		t.Fatalf("got %d %v", code, b)
	}
}

func TestHTTPRoleGuardOnSessionRevoke(t *testing.T) {
	e := newEnv(t, auth.Config{})
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	e.seedStaff(t, e.A, "c@a.test", auth.RoleCounterStaff)
	login := func(email string) string {
		_, _, b := e.call(t, "POST", "a.test", "/v1/auth/staff/login", "", map[string]string{"email": email, "password": goodPassword})
		return str(b, "access_token")
	}
	owner, counter := login("o@a.test"), login("c@a.test")
	_, _, me := e.call(t, "GET", "a.test", "/v1/auth/me", counter, nil)
	target := str(me, "session")
	if target == "" {
		t.Fatalf("no session uuid: %v", me)
	}
	if code, _, b := e.call(t, "POST", "a.test", "/v1/auth/sessions/"+target+"/revoke", counter, nil); code != 403 || errCode(b) != "forbidden" {
		t.Fatalf("counter revoke: %d %v", code, b)
	}
	if code, _, _ := e.call(t, "POST", "a.test", "/v1/auth/sessions/not-a-uuid/revoke", owner, nil); code != 404 {
		t.Fatalf("bad uuid: %d", code)
	}
	if code, _, _ := e.call(t, "POST", "a.test", "/v1/auth/sessions/"+target+"/revoke", owner, nil); code != 204 {
		t.Fatalf("owner revoke: %d", code)
	}
	if code, _, _ := e.call(t, "GET", "a.test", "/v1/auth/me", counter, nil); code != 401 {
		t.Fatalf("revoked session: %d", code)
	}
}
