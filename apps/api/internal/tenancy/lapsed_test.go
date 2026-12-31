package tenancy

import (
	"testing"
	"time"
)

func TestCheckRequestForLapsedTenant(t *testing.T) {
	now := time.Date(2026, 12, 31, 20, 0, 0, 0, time.UTC) // 1 January 2027 in IST
	day := func(y int, m time.Month, d int) *time.Time {
		v := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
		return &v
	}
	lapsed := Tenant{Status: StatusLapsed, ExportUntil: day(2027, 1, 1)}
	for _, c := range []struct {
		method, path string
		ok           bool
	}{
		{"POST", "/v1/auth/staff/login", true},
		{"POST", "/v1/auth/staff/login/totp", true},
		{"POST", "/v1/auth/staff/login/totp/setup", true},
		{"POST", "/v1/auth/staff/login/totp/confirm", true},
		{"POST", "/v1/auth/customer/otp/request", true},
		{"POST", "/v1/auth/customer/otp/verify", true},
		{"POST", "/v1/auth/refresh", true},
		{"POST", "/v1/admin/exports", true},
		{"POST", "/v1/admin/exports/11111111-1111-1111-1111-111111111111/link", true},
		{"GET", "/v1/admin/exports", true},
		{"PUT", "/v1/auth/refresh", false},
		{"DELETE", "/v1/admin/exports", false},
		{"POST", "/v1/admin/exports/a/b/link", false},
		{"POST", "/v1/admin/exports//link", false},
		{"POST", "/v1/admin/exports/link", false},
		{"POST", "/v1/auth/staff/password/forgot", false},
		{"POST", "/v1/auth/staff/totp/setup", false},
		{"POST", "/v1/withdrawals", false},
	} {
		if err := lapsed.CheckRequest(c.method, c.path, now); (err == nil) != c.ok {
			t.Errorf("%s %s: %v", c.method, c.path, err)
		}
	}

	over := Tenant{Status: StatusLapsed, ExportUntil: day(2026, 12, 31)}
	if err := over.CheckRequest("POST", "/v1/admin/exports", now); err != ErrLapsed {
		t.Errorf("export after the date: %v", err)
	}
	if err := over.CheckRequest("POST", "/v1/auth/refresh", now); err != nil {
		t.Errorf("sign in after the date: %v", err)
	}
	if err := (Tenant{Status: StatusSuspended}).CheckRequest("POST", "/v1/auth/refresh", now); err != ErrSuspended {
		t.Errorf("suspended: %v", err)
	}
}
