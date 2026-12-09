package auth_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
)

var m1 = auth.Meta{IP: "10.0.0.1"}

func TestCustomerOTPLoginCreatesAndReusesAccount(t *testing.T) {
	e := newEnv(t, auth.Config{})
	first := e.loginCustomer(t, e.A, "+91 98765 43210")
	if !first.IsNewCustomer || first.Subject.Type != auth.SubjectCustomer || first.Subject.Role != nil {
		t.Fatalf("first login: %+v", first)
	}
	if n := e.count(t, `SELECT count(*) FROM customers WHERE tenant_id = $1 AND phone = '9876543210'`, e.A.ID); n != 1 {
		t.Fatalf("customers = %d", n)
	}
	e.Clock.Advance(time.Minute)
	second := e.loginCustomer(t, e.A, "9876543210")
	if second.IsNewCustomer || second.Subject.UUID != first.Subject.UUID {
		t.Fatalf("second login: %+v", second)
	}
	if n := e.auditCount(t, e.A, "customer_login"); n != 2 {
		t.Fatalf("customer_login rows = %d", n)
	}
	if n := e.auditCount(t, e.A, "customer_otp_requested"); n != 2 {
		t.Fatalf("customer_otp_requested rows = %d", n)
	}
	p, err := e.Svc.Authenticate(e.ctx(e.A), second.AccessToken)
	if err != nil || p.Type != auth.SubjectCustomer || p.SubjectUUID != first.Subject.UUID || p.CustomerID == 0 {
		t.Fatalf("authenticate: %+v %v", p, err)
	}
}

func TestCustomerAccountsAreSeparatePerTenant(t *testing.T) {
	e := newEnv(t, auth.Config{})
	a := e.loginCustomer(t, e.A, "9876543210")
	b := e.loginCustomer(t, e.B, "9876543210")
	if a.Subject.UUID == b.Subject.UUID {
		t.Fatal("same customer across tenants")
	}
	// A token from one tenant means nothing in the other.
	if _, err := e.Svc.Authenticate(e.ctx(e.B), a.AccessToken); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("got %v", err)
	}
	if _, err := e.Svc.Refresh(e.ctx(e.B), a.RefreshToken, m1); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("got %v", err)
	}
}

func TestOTPIsStoredHashedOnly(t *testing.T) {
	e := newEnv(t, auth.Config{})
	if _, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543210", m1); err != nil {
		t.Fatal(err)
	}
	otp := e.Sender.last(t).OTP
	if len(otp) != 6 {
		t.Fatalf("otp %q", otp)
	}
	var stored string
	if err := e.DB.Admin.QueryRow(ctxBG, `SELECT otp_hash FROM otp_challenges`).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if stored == otp || strings.Contains(stored, otp) || len(stored) != 64 {
		t.Fatalf("stored %q", stored)
	}
	if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%' || $1 || '%'`, otp); n != 0 {
		t.Fatal("otp leaked into audit")
	}
	if e.Sender.sent[0].Phone != "9876543210" {
		t.Fatalf("sender got %q", e.Sender.sent[0].Phone)
	}
}

func TestOTPRejectsBadInput(t *testing.T) {
	e := newEnv(t, auth.Config{})
	if _, err := e.Svc.RequestOTP(e.ctx(e.A), "12345", m1); !errors.Is(err, auth.ErrInvalidPhone) {
		t.Fatalf("got %v", err)
	}
	if _, err := e.Svc.VerifyOTP(e.ctx(e.A), "nope", "123456", m1); !errors.Is(err, auth.ErrInvalidPhone) {
		t.Fatalf("got %v", err)
	}
	// No code was ever requested.
	if _, err := e.Svc.VerifyOTP(e.ctx(e.A), "9876543210", "123456", m1); !errors.Is(err, auth.ErrInvalidOTP) {
		t.Fatalf("got %v", err)
	}
}

func TestOTPWrongCodeThenRightCode(t *testing.T) {
	e := newEnv(t, auth.Config{})
	if _, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543210", m1); err != nil {
		t.Fatal(err)
	}
	right := e.Sender.last(t).OTP
	wrong := "000000"
	if right == wrong {
		wrong = "111111"
	}
	if _, err := e.Svc.VerifyOTP(e.ctx(e.A), "9876543210", wrong, m1); !errors.Is(err, auth.ErrInvalidOTP) {
		t.Fatalf("got %v", err)
	}
	if _, err := e.Svc.VerifyOTP(e.ctx(e.A), "9876543210", right, m1); err != nil {
		t.Fatalf("right code after one miss: %v", err)
	}
	if n := e.auditCount(t, e.A, "customer_login_failed"); n != 1 {
		t.Fatalf("failed rows = %d", n)
	}
}

func TestOTPDiesAfterMaxAttempts(t *testing.T) {
	e := newEnv(t, auth.Config{OTPVerifyPerPhone: 100})
	if _, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543210", m1); err != nil {
		t.Fatal(err)
	}
	right := e.Sender.last(t).OTP
	wrong := "000000"
	if right == wrong {
		wrong = "111111"
	}
	for i := 0; i < 5; i++ {
		if _, err := e.Svc.VerifyOTP(e.ctx(e.A), "9876543210", wrong, m1); !errors.Is(err, auth.ErrInvalidOTP) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	// Out of tries: the right code no longer works.
	if _, err := e.Svc.VerifyOTP(e.ctx(e.A), "9876543210", right, m1); !errors.Is(err, auth.ErrInvalidOTP) {
		t.Fatalf("got %v", err)
	}
}

func TestOTPVerifyRateLimit(t *testing.T) {
	e := newEnv(t, auth.Config{OTPVerifyPerPhone: 3})
	if _, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543210", m1); err != nil {
		t.Fatal(err)
	}
	right := e.Sender.last(t).OTP
	wrong := "000000"
	if right == wrong {
		wrong = "111111"
	}
	for i := 0; i < 3; i++ {
		_, _ = e.Svc.VerifyOTP(e.ctx(e.A), "9876543210", wrong, m1)
	}
	_, err := e.Svc.VerifyOTP(e.ctx(e.A), "9876543210", right, m1)
	if _, ok := isRateLimited(err); !ok {
		t.Fatalf("got %v", err)
	}
	if n := e.auditCount(t, e.A, "customer_login_blocked"); n != 1 {
		t.Fatalf("blocked rows = %d", n)
	}
}

func TestOTPExpiresAndCannotBeReused(t *testing.T) {
	e := newEnv(t, auth.Config{})
	if _, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543210", m1); err != nil {
		t.Fatal(err)
	}
	otp := e.Sender.last(t).OTP
	e.Clock.Advance(6 * time.Minute)
	if _, err := e.Svc.VerifyOTP(e.ctx(e.A), "9876543210", otp, m1); !errors.Is(err, auth.ErrInvalidOTP) {
		t.Fatalf("expired: %v", err)
	}
	tok := e.loginCustomer(t, e.A, "9876543210")
	if tok.AccessToken == "" {
		t.Fatal("no token")
	}
	used := e.Sender.last(t).OTP
	if _, err := e.Svc.VerifyOTP(e.ctx(e.A), "9876543210", used, m1); !errors.Is(err, auth.ErrInvalidOTP) {
		t.Fatalf("reuse: %v", err)
	}
}

func TestNewOTPReplacesOldOne(t *testing.T) {
	e := newEnv(t, auth.Config{})
	if _, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543210", m1); err != nil {
		t.Fatal(err)
	}
	old := e.Sender.last(t).OTP
	e.Clock.Advance(time.Minute)
	if _, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543210", m1); err != nil {
		t.Fatal(err)
	}
	fresh := e.Sender.last(t).OTP
	if old != fresh {
		if _, err := e.Svc.VerifyOTP(e.ctx(e.A), "9876543210", old, m1); !errors.Is(err, auth.ErrInvalidOTP) {
			t.Fatalf("old code: %v", err)
		}
	}
	if _, err := e.Svc.VerifyOTP(e.ctx(e.A), "9876543210", fresh, m1); err != nil {
		t.Fatalf("fresh code: %v", err)
	}
}

func TestOTPCodeIsBoundToTenantAndPhone(t *testing.T) {
	e := newEnv(t, auth.Config{})
	if _, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543210", m1); err != nil {
		t.Fatal(err)
	}
	otp := e.Sender.last(t).OTP
	if _, err := e.Svc.VerifyOTP(e.ctx(e.B), "9876543210", otp, m1); !errors.Is(err, auth.ErrInvalidOTP) {
		t.Fatalf("other tenant: %v", err)
	}
	if _, err := e.Svc.VerifyOTP(e.ctx(e.A), "9876543211", otp, m1); !errors.Is(err, auth.ErrInvalidOTP) {
		t.Fatalf("other phone: %v", err)
	}
}

func TestOTPRequestCooldown(t *testing.T) {
	e := newEnv(t, auth.Config{})
	if _, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543210", m1); err != nil {
		t.Fatal(err)
	}
	e.Clock.Advance(10 * time.Second)
	_, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543210", m1)
	rl, ok := isRateLimited(err)
	if !ok || rl.RetryAfter < 19*time.Second || rl.RetryAfter > 21*time.Second {
		t.Fatalf("got %v %+v", err, rl)
	}
	if e.Sender.count() != 1 {
		t.Fatalf("sent %d codes", e.Sender.count())
	}
	e.Clock.Advance(21 * time.Second)
	if _, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543210", m1); err != nil {
		t.Fatalf("after cooldown: %v", err)
	}
}

func TestOTPRequestRateLimitPerPhone(t *testing.T) {
	e := newEnv(t, auth.Config{})
	for i := 0; i < 5; i++ {
		if _, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543210", auth.Meta{IP: "10.3.0." + string(rune('1'+i))}); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
		e.Clock.Advance(31 * time.Second)
	}
	_, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543210", auth.Meta{IP: "10.3.0.9"})
	if _, ok := isRateLimited(err); !ok {
		t.Fatalf("got %v", err)
	}
	if e.Sender.count() != 5 {
		t.Fatalf("sent %d codes", e.Sender.count())
	}
	// Another phone is fine.
	if _, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543299", auth.Meta{IP: "10.3.0.9"}); err != nil {
		t.Fatal(err)
	}
	// Once the window passes the first phone works again.
	e.Clock.Advance(16 * time.Minute)
	if _, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543210", auth.Meta{IP: "10.3.0.9"}); err != nil {
		t.Fatalf("after window: %v", err)
	}
}

func TestOTPRequestRateLimitPerIP(t *testing.T) {
	e := newEnv(t, auth.Config{OTPRequestPerIP: 3})
	for i := 0; i < 3; i++ {
		if _, err := e.Svc.RequestOTP(e.ctx(e.A), "98765432"+string(rune('1'+i))+"0", auth.Meta{IP: "10.4.0.1"}); err != nil {
			t.Fatalf("request %d: %v", i, err)
		}
	}
	_, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543290", auth.Meta{IP: "10.4.0.1"})
	if _, ok := isRateLimited(err); !ok {
		t.Fatalf("got %v", err)
	}
	if _, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543290", auth.Meta{IP: "10.4.0.2"}); err != nil {
		t.Fatalf("other ip: %v", err)
	}
}

func TestOTPSendFailureIsReported(t *testing.T) {
	e := newEnv(t, auth.Config{})
	// With the code held in Redis and delivered by an event, "could not send" is a failure to hold the code.
	e.Events.Redis.Close()
	if _, err := e.Svc.RequestOTP(e.ctx(e.A), "9876543210", m1); !errors.Is(err, auth.ErrSendFailed) {
		t.Fatalf("got %v", err)
	}
}

func TestOTPRequiresTenant(t *testing.T) {
	e := newEnv(t, auth.Config{})
	if _, err := e.Svc.RequestOTP(ctxBG, "9876543210", m1); err == nil {
		t.Fatal("expected error without tenant")
	}
	if _, err := e.Svc.StaffLogin(ctxBG, "a@a.test", goodPassword, m1); err == nil {
		t.Fatal("expected error without tenant")
	}
}
