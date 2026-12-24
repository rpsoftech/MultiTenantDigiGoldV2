package auth_test

import (
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
)

// httpSignIn signs a staff member in over HTTP and returns the response body.
func httpSignIn(t *testing.T, e *env, email string) map[string]any {
	t.Helper()
	code, _, b := e.call(t, "POST", "a.test", "/v1/auth/staff/login", "", map[string]string{"email": email, "password": goodPassword})
	if code != 200 {
		t.Fatalf("login: %d %v", code, b)
	}
	return b
}

func codeList(m map[string]any) []string {
	var out []string
	l, _ := m["recovery_codes"].([]any)
	for _, v := range l {
		s, _ := v.(string)
		out = append(out, s)
	}
	return out
}

// A signed in staff member sets up a second factor, confirms it and asks for new recovery codes.
func TestHTTPStaffTOTPSetupConfirmAndRecoveryCodes(t *testing.T) {
	e := mfaEnv(t, nil)
	e.seedStaff(t, e.A, "c@a.test", auth.RoleCounterStaff)
	access := str(httpSignIn(t, e, "c@a.test"), "access_token")
	post := func(path, bearer string, body any) (int, map[string]any) {
		t.Helper()
		code, _, b := e.call(t, "POST", "a.test", "/v1/auth/staff/totp/"+path, bearer, body)
		return code, b
	}
	for _, path := range []string{"setup", "confirm", "recovery-codes"} {
		if code, _ := post(path, "", map[string]string{"code": "123456"}); code != 401 {
			t.Errorf("%s without a token: %d", path, code)
		}
	}
	for _, path := range []string{"confirm", "recovery-codes"} {
		if code, b := post(path, access, map[string]string{}); code != 400 || errCode(b) != "bad_request" {
			t.Errorf("%s without a code: %d %v", path, code, b)
		}
		if code, b := post(path, access, map[string]string{"code": "123456"}); code != 409 || errCode(b) != "not_enrolled" {
			t.Errorf("%s before setup: %d %v", path, code, b)
		}
	}

	code, b := post("setup", access, nil)
	if code != 200 || str(b, "secret") == "" || str(b, "otpauth_uri") == "" {
		t.Fatalf("setup: %d %v", code, b)
	}
	secret := b32secret(t, str(b, "secret"))
	// A code that is not the current one, nor one step beside it.
	if code, b := post("confirm", access, map[string]string{"code": auth.TOTPCode(secret, e.Clock.Now().Add(time.Hour))}); code != 401 || errCode(b) != "invalid_code" {
		t.Errorf("confirm with a wrong code: %d %v", code, b)
	}
	code, b = post("confirm", access, map[string]string{"code": auth.TOTPCode(secret, e.Clock.Now())})
	first := codeList(b)
	if code != 200 || len(first) != 8 {
		t.Fatalf("confirm: %d %v", code, b)
	}
	if code, b := post("setup", access, nil); code != 409 || errCode(b) != "already_enrolled" {
		t.Errorf("second setup: %d %v", code, b)
	}

	// The next time step: a used code is not taken twice.
	e.Clock.Advance(30 * time.Second)
	code, b = post("recovery-codes", access, map[string]string{"code": auth.TOTPCode(secret, e.Clock.Now())})
	second := codeList(b)
	if code != 200 || len(second) != 8 || second[0] == first[0] {
		t.Fatalf("new recovery codes: %d %v", code, b)
	}
}

// A role that must have a second factor enrols and signs in with the challenge of the password step.
func TestHTTPStaffTOTPAtSignIn(t *testing.T) {
	e := mfaEnv(t, nil)
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	challenge := func() string {
		t.Helper()
		b := httpSignIn(t, e, "o@a.test")
		mfa, _ := b["mfa"].(map[string]any)
		if str(mfa, "token") == "" || str(b, "access_token") != "" {
			t.Fatalf("want a challenge and no tokens: %v", b)
		}
		return str(mfa, "token")
	}
	post := func(path string, body map[string]string) (int, map[string]any) {
		t.Helper()
		code, _, b := e.call(t, "POST", "a.test", "/v1/auth/staff/login/totp"+path, "", body)
		return code, b
	}

	token := challenge()
	code, b := post("/setup", map[string]string{"mfa_token": token})
	if code != 200 || str(b, "secret") == "" {
		t.Fatalf("setup: %d %v", code, b)
	}
	secret := b32secret(t, str(b, "secret"))
	code, b = post("/confirm", map[string]string{"mfa_token": token, "code": auth.TOTPCode(secret, e.Clock.Now())})
	if code != 200 || str(b, "access_token") == "" || len(codeList(b)) != 8 {
		t.Fatalf("confirm: %d %v", code, b)
	}

	e.Clock.Advance(30 * time.Second)
	code, b = post("", map[string]string{"mfa_token": challenge(), "code": auth.TOTPCode(secret, e.Clock.Now())})
	if code != 200 || str(b, "access_token") == "" {
		t.Fatalf("sign in with a code: %d %v", code, b)
	}
}
