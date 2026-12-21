package auth_test

import (
	"context"
	"crypto/rand"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

var m2 = auth.Meta{IP: "10.0.0.2", UserAgent: "ua"}

func testKeys(t *testing.T) *secretbox.Keyring {
	t.Helper()
	k := make([]byte, secretbox.KeySize)
	if _, err := rand.Read(k); err != nil {
		t.Fatal(err)
	}
	ring, err := secretbox.NewKeyring(map[string][]byte{"k1": k}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	return ring
}

// mfaEnv is an environment where the owner role needs a second factor and time is fixed at a step boundary.
func mfaEnv(t *testing.T, mod func(*auth.Config)) *env {
	t.Helper()
	cfg := auth.Config{Keys: testKeys(t), TOTPRequiredRoles: []string{auth.RoleOwner}}
	if mod != nil {
		mod(&cfg)
	}
	e := newEnv(t, cfg)
	e.Clock.t = time.Unix(1_800_000_010/30*30, 0)
	return e
}

func b32secret(t *testing.T, s string) []byte {
	t.Helper()
	b, err := base32NoPad(s)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// enrolled walks the forced enrolment of a staff member and returns the secret and the recovery codes.
func enrolled(t *testing.T, e *env, tn testutil.Tenant, email string) (secret []byte, codes []string) {
	t.Helper()
	ctx := e.ctx(tn)
	login, err := e.Svc.StaffLogin(ctx, email, goodPassword, m2)
	if err != nil {
		t.Fatal(err)
	}
	if login.MFA == nil || login.MFA.Status != auth.MFAEnrollmentRequired || login.AccessToken != "" {
		t.Fatalf("want an enrolment challenge and no tokens: %+v", login)
	}
	en, err := e.Svc.BeginEnrollmentByChallenge(ctx, login.MFA.Token, m2)
	if err != nil {
		t.Fatal(err)
	}
	secret = b32secret(t, en.Secret)
	if !strings.HasPrefix(en.OTPAuthURI, "otpauth://totp/") || !strings.Contains(en.OTPAuthURI, en.Secret) {
		t.Fatalf("otpauth uri: %s", en.OTPAuthURI)
	}
	tok, err := e.Svc.ConfirmEnrollmentByChallenge(ctx, login.MFA.Token, auth.TOTPCode(secret, e.Clock.Now()), m2)
	if err != nil {
		t.Fatal(err)
	}
	if tok.AccessToken == "" || len(tok.RecoveryCodes) != 8 {
		t.Fatalf("confirm: %+v", tok)
	}
	return secret, tok.RecoveryCodes
}

func TestOwnerMustEnrolBeforeAnySession(t *testing.T) {
	e := mfaEnv(t, nil)
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	secret, codes := enrolled(t, e, e.A, "o@a.test")

	// No session existed before the code was confirmed: exactly the one made by the confirmation.
	if n := e.count(t, `SELECT count(*) FROM auth_sessions WHERE tenant_id = $1`, e.A.ID); n != 1 {
		t.Fatalf("sessions = %d", n)
	}
	// The secret is sealed: neither the raw bytes nor the base32 text are in the row.
	var ct, dek []byte
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT ciphertext, wrapped_dek FROM staff_totp WHERE tenant_id = $1`, e.A.ID).Scan(&ct, &dek); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ct), string(secret)) || strings.Contains(string(dek), string(secret)) {
		t.Fatal("secret stored in the clear")
	}
	// Recovery codes are stored hashed only.
	for _, c := range codes {
		if n := e.count(t, `SELECT count(*) FROM staff_recovery_codes WHERE code_hash ILIKE '%' || $1 || '%'`, strings.ReplaceAll(c, "-", "")); n != 0 {
			t.Fatal("recovery code stored in the clear")
		}
	}
	// Nothing secret reached the audit trail.
	for _, s := range append([]string{base32Text(secret)}, codes...) {
		if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE detail::text ILIKE '%' || $1 || '%'`, s); n != 0 {
			t.Fatalf("audit row holds a secret: %q", s)
		}
	}
	for _, a := range []string{"staff_totp_setup_started", "staff_totp_enabled"} {
		if n := e.auditCount(t, e.A, a); n != 1 {
			t.Errorf("%s rows = %d", a, n)
		}
	}
}

func TestLoginWithCodeReplayAndSkew(t *testing.T) {
	e := mfaEnv(t, nil)
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	secret, _ := enrolled(t, e, e.A, "o@a.test")
	ctx := e.ctx(e.A)

	login := func() *auth.MFAChallenge {
		t.Helper()
		l, err := e.Svc.StaffLogin(ctx, "o@a.test", goodPassword, m2)
		if err != nil || l.MFA == nil || l.MFA.Status != auth.MFARequired {
			t.Fatalf("login: %+v %v", l, err)
		}
		return l.MFA
	}
	// The enrolment consumed the code of this step, so the same code is a replay.
	if _, err := e.Svc.VerifyStaffMFA(ctx, login().Token, auth.TOTPCode(secret, e.Clock.Now()), "", m2); !errors.Is(err, auth.ErrInvalidCode) {
		t.Fatalf("replay of the enrolment code: %v", err)
	}
	// The next step works, once.
	e.Clock.Advance(30 * time.Second)
	code := auth.TOTPCode(secret, e.Clock.Now())
	tok, err := e.Svc.VerifyStaffMFA(ctx, login().Token, code, "", m2)
	if err != nil || tok.AccessToken == "" || tok.Subject.Role == nil || *tok.Subject.Role != auth.RoleOwner {
		t.Fatalf("verify: %+v %v", tok, err)
	}
	if _, err := e.Svc.VerifyStaffMFA(ctx, login().Token, code, "", m2); !errors.Is(err, auth.ErrInvalidCode) {
		t.Fatalf("same code twice: %v", err)
	}
	// One step of clock drift is fine, two are not.
	e.Clock.Advance(30 * time.Second)
	if _, err := e.Svc.VerifyStaffMFA(ctx, login().Token, auth.TOTPCode(secret, e.Clock.Now().Add(30*time.Second)), "", m2); err != nil {
		t.Fatalf("code from the next step: %v", err)
	}
	e.Clock.Advance(5 * time.Minute)
	if _, err := e.Svc.VerifyStaffMFA(ctx, login().Token, auth.TOTPCode(secret, e.Clock.Now().Add(-90*time.Second)), "", m2); !errors.Is(err, auth.ErrInvalidCode) {
		t.Fatalf("stale code: %v", err)
	}
}

func TestRecoveryCodeWorksOnce(t *testing.T) {
	e := mfaEnv(t, nil)
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	_, codes := enrolled(t, e, e.A, "o@a.test")
	ctx := e.ctx(e.A)
	next := func() string {
		l, err := e.Svc.StaffLogin(ctx, "o@a.test", goodPassword, m2)
		if err != nil || l.MFA == nil {
			t.Fatalf("login: %+v %v", l, err)
		}
		return l.MFA.Token
	}
	// Lower case and a space instead of the dash still match.
	if _, err := e.Svc.VerifyStaffMFA(ctx, next(), "", strings.ToLower(strings.Replace(codes[0], "-", " ", 1)), m2); err != nil {
		t.Fatalf("recovery code: %v", err)
	}
	if _, err := e.Svc.VerifyStaffMFA(ctx, next(), "", codes[0], m2); !errors.Is(err, auth.ErrInvalidCode) {
		t.Fatalf("recovery code twice: %v", err)
	}
	if _, err := e.Svc.VerifyStaffMFA(ctx, next(), "", codes[1], m2); err != nil {
		t.Fatalf("second recovery code: %v", err)
	}
	if n := e.auditCount(t, e.A, "staff_recovery_code_used"); n != 2 {
		t.Fatalf("recovery audit rows = %d", n)
	}
}

func TestWrongCodesAreRateLimitedAndAudited(t *testing.T) {
	e := mfaEnv(t, func(c *auth.Config) { c.TOTPFailPerStaff = 3; c.MFAMaxAttempts = 100 })
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	secret, _ := enrolled(t, e, e.A, "o@a.test")
	ctx := e.ctx(e.A)
	e.Clock.Advance(30 * time.Second)

	l, err := e.Svc.StaffLogin(ctx, "o@a.test", goodPassword, m2)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if _, err := e.Svc.VerifyStaffMFA(ctx, l.MFA.Token, "000000", "", m2); !errors.Is(err, auth.ErrInvalidCode) {
			t.Fatalf("wrong code %d: %v", i, err)
		}
	}
	// Even the right code is refused while the limit holds, and the refusal says when to come back.
	_, err = e.Svc.VerifyStaffMFA(ctx, l.MFA.Token, auth.TOTPCode(secret, e.Clock.Now()), "", m2)
	rl, ok := isRateLimited(err)
	if !ok || rl.RetryAfter <= 0 {
		t.Fatalf("want rate limited, got %v", err)
	}
	if n := e.auditCount(t, e.A, "staff_totp_failed"); n != 3 {
		t.Fatalf("failed rows = %d", n)
	}
	if n := e.auditCount(t, e.A, "staff_totp_blocked"); n != 1 {
		t.Fatalf("blocked rows = %d", n)
	}
	// The window passes and the member can sign in again.
	e.Clock.Advance(16 * time.Minute)
	l, err = e.Svc.StaffLogin(ctx, "o@a.test", goodPassword, m2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Svc.VerifyStaffMFA(ctx, l.MFA.Token, auth.TOTPCode(secret, e.Clock.Now()), "", m2); err != nil {
		t.Fatalf("after the window: %v", err)
	}
}

func TestChallengeDiesAfterTooManyWrongCodes(t *testing.T) {
	e := mfaEnv(t, func(c *auth.Config) { c.MFAMaxAttempts = 2 })
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	secret, _ := enrolled(t, e, e.A, "o@a.test")
	ctx := e.ctx(e.A)
	e.Clock.Advance(30 * time.Second)
	l, _ := e.Svc.StaffLogin(ctx, "o@a.test", goodPassword, m2)
	for i := 0; i < 2; i++ {
		_, _ = e.Svc.VerifyStaffMFA(ctx, l.MFA.Token, "000000", "", m2)
	}
	if _, err := e.Svc.VerifyStaffMFA(ctx, l.MFA.Token, auth.TOTPCode(secret, e.Clock.Now()), "", m2); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("dead challenge: %v", err)
	}
}

func TestChallengeExpires(t *testing.T) {
	e := mfaEnv(t, nil)
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	secret, _ := enrolled(t, e, e.A, "o@a.test")
	ctx := e.ctx(e.A)
	e.Clock.Advance(30 * time.Second)
	l, _ := e.Svc.StaffLogin(ctx, "o@a.test", goodPassword, m2)
	e.Clock.Advance(6 * time.Minute)
	if _, err := e.Svc.VerifyStaffMFA(ctx, l.MFA.Token, auth.TOTPCode(secret, e.Clock.Now()), "", m2); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("expired challenge: %v", err)
	}
}

func TestOtherRolesUseTOTPOnlyWhenEnrolled(t *testing.T) {
	e := mfaEnv(t, nil)
	e.seedStaff(t, e.A, "c@a.test", auth.RoleCounterStaff)
	ctx := e.ctx(e.A)
	tok, err := e.Svc.StaffLogin(ctx, "c@a.test", goodPassword, m2)
	if err != nil || tok.AccessToken == "" || tok.MFA != nil {
		t.Fatalf("counter staff needs no code: %+v %v", tok, err)
	}
	p, _ := e.Svc.Authenticate(ctx, tok.AccessToken)
	if _, err := e.Svc.ConfirmEnrollment(ctx, p, "123456", m2); !errors.Is(err, auth.ErrNotEnrolled) {
		t.Fatalf("confirm before setup: %v", err)
	}
	en, err := e.Svc.BeginEnrollment(ctx, p, m2)
	if err != nil {
		t.Fatal(err)
	}
	secret := b32secret(t, en.Secret)
	if _, err := e.Svc.ConfirmEnrollment(ctx, p, "000000", m2); !errors.Is(err, auth.ErrInvalidCode) {
		t.Fatalf("wrong confirm code: %v", err)
	}
	if n := e.auditCount(t, e.A, "staff_totp_failed"); n != 1 {
		t.Fatalf("a wrong confirm code must be audited: %d", n)
	}
	codes, err := e.Svc.ConfirmEnrollment(ctx, p, auth.TOTPCode(secret, e.Clock.Now()), m2)
	if err != nil || len(codes) != 8 {
		t.Fatalf("confirm: %v %v", codes, err)
	}
	if _, err := e.Svc.BeginEnrollment(ctx, p, m2); !errors.Is(err, auth.ErrAlreadyEnrolled) {
		t.Fatalf("setup twice: %v", err)
	}
	// From now on the password alone is not enough.
	l, err := e.Svc.StaffLogin(ctx, "c@a.test", goodPassword, m2)
	if err != nil || l.MFA == nil || l.MFA.Status != auth.MFARequired || l.AccessToken != "" {
		t.Fatalf("enrolled login: %+v %v", l, err)
	}
	// New recovery codes need a current code, and replace the old ones.
	e.Clock.Advance(30 * time.Second)
	if _, err := e.Svc.NewRecoveryCodes(ctx, p, "000000", m2); !errors.Is(err, auth.ErrInvalidCode) {
		t.Fatalf("renew with a wrong code: %v", err)
	}
	fresh, err := e.Svc.NewRecoveryCodes(ctx, p, auth.TOTPCode(secret, e.Clock.Now()), m2)
	if err != nil || len(fresh) != 8 {
		t.Fatalf("renew: %v %v", fresh, err)
	}
	if _, err := e.Svc.VerifyStaffMFA(ctx, l.MFA.Token, "", codes[0], m2); !errors.Is(err, auth.ErrInvalidCode) {
		t.Fatalf("old recovery code after renewal: %v", err)
	}
	if _, err := e.Svc.VerifyStaffMFA(ctx, l.MFA.Token, "", fresh[0], m2); err != nil {
		t.Fatalf("new recovery code: %v", err)
	}
}

func TestRequiredRoleFailsClosedWithoutKeys(t *testing.T) {
	e := newEnv(t, auth.Config{TOTPRequiredRoles: []string{auth.RoleOwner}}) // no master keys
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	tok, err := e.Svc.StaffLogin(e.ctx(e.A), "o@a.test", goodPassword, m2)
	if !errors.Is(err, auth.ErrMFAUnavailable) || tok.AccessToken != "" {
		t.Fatalf("must refuse, not skip the second factor: %+v %v", tok, err)
	}
	if n := e.count(t, `SELECT count(*) FROM auth_sessions`); n != 0 {
		t.Fatal("a session was opened")
	}
}

func TestSecondFactorIsTenantScoped(t *testing.T) {
	e := mfaEnv(t, nil)
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	e.seedStaff(t, e.B, "o@b.test", auth.RoleOwner)
	secretA, _ := enrolled(t, e, e.A, "o@a.test")
	ctxA, ctxB := e.ctx(e.A), e.ctx(e.B)
	e.Clock.Advance(30 * time.Second)

	// A challenge of tenant A is worthless in tenant B, even with the right code.
	l, _ := e.Svc.StaffLogin(ctxA, "o@a.test", goodPassword, m2)
	if _, err := e.Svc.VerifyStaffMFA(ctxB, l.MFA.Token, auth.TOTPCode(secretA, e.Clock.Now()), "", m2); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("cross tenant challenge: %v", err)
	}
	if _, err := e.Svc.BeginEnrollmentByChallenge(ctxB, l.MFA.Token, m2); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("cross tenant enrolment: %v", err)
	}
	// A session made through the second step opens only in its own tenant.
	tok, err := e.Svc.VerifyStaffMFA(ctxA, l.MFA.Token, auth.TOTPCode(secretA, e.Clock.Now()), "", m2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Svc.Authenticate(ctxB, tok.AccessToken); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("staff session of A in tenant B: %v", err)
	}
	// Tenant B sees none of the second factor rows of A.
	for _, table := range []string{"staff_totp", "staff_recovery_codes", "staff_mfa_challenges"} {
		var n int
		err := e.DB.App.WithTenantTx(ctxB, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, "SELECT count(*) FROM "+table).Scan(&n)
		})
		if err != nil || n != 0 {
			t.Errorf("%s visible to the other tenant: %d %v", table, n, err)
		}
	}
}

func TestStaffLoginOverHTTPWithSecondFactor(t *testing.T) {
	e := mfaEnv(t, nil)
	e.seedStaff(t, e.A, "o@a.test", auth.RoleOwner)
	post := func(path string, body map[string]any) (int, map[string]any) {
		st, _, out := e.call(t, "POST", "a.test", path, "", body)
		return st, out
	}
	st, out := post("/v1/auth/staff/login", map[string]any{"email": "o@a.test", "password": goodPassword})
	mfa, _ := out["mfa"].(map[string]any)
	if st != 200 || mfa == nil || mfa["status"] != "enrollment_required" || out["access_token"] != nil {
		t.Fatalf("login: %d %v", st, out)
	}
	token := mfa["token"].(string)
	st, out = post("/v1/auth/staff/login/totp/setup", map[string]any{"mfa_token": token})
	secret, _ := out["secret"].(string)
	if st != 200 || secret == "" {
		t.Fatalf("setup: %d %v", st, out)
	}
	if st, _ = post("/v1/auth/staff/login/totp/confirm", map[string]any{"mfa_token": token, "code": "000000"}); st != 401 {
		t.Fatalf("wrong code: %d", st)
	}
	st, out = post("/v1/auth/staff/login/totp/confirm", map[string]any{"mfa_token": token, "code": auth.TOTPCode(b32secret(t, secret), e.Clock.Now())})
	if st != 200 || out["access_token"] == nil || out["recovery_codes"] == nil {
		t.Fatalf("confirm: %d %v", st, out)
	}
	// The next login asks for a code, and a body with both kinds of code is refused.
	e.Clock.Advance(30 * time.Second)
	_, out = post("/v1/auth/staff/login", map[string]any{"email": "o@a.test", "password": goodPassword})
	token = out["mfa"].(map[string]any)["token"].(string)
	if st, _ = post("/v1/auth/staff/login/totp", map[string]any{"mfa_token": token, "code": "123456", "recovery_code": "AAAAA-BBBBB"}); st != 400 {
		t.Fatalf("both codes: %d", st)
	}
	st, out = post("/v1/auth/staff/login/totp", map[string]any{"mfa_token": token, "code": auth.TOTPCode(b32secret(t, secret), e.Clock.Now())})
	if st != 200 || out["access_token"] == nil {
		t.Fatalf("verify: %d %v", st, out)
	}
	// The session works, and a customer-less token of this tenant is refused by another host.
	if st, _, _ := e.call(t, "GET", "a.test", "/v1/auth/me", out["access_token"].(string), nil); st != 200 {
		t.Fatalf("me: %d", st)
	}
	if st, _, _ := e.call(t, "GET", "b.test", "/v1/auth/me", out["access_token"].(string), nil); st != 401 {
		t.Fatalf("token of A on host B: %d", st)
	}
}
