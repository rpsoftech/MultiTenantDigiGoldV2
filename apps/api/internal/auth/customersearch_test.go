package auth_test

import (
	"context"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

const searchPath = "/v1/admin/customers/search"

// customerRow adds a customer with a name straight to the tables and returns the public uuid.
func (e *env) customerRow(t *testing.T, tn testutil.Tenant, phone, first, last string) string {
	t.Helper()
	var uuid string
	if err := e.DB.Admin.QueryRow(context.Background(),
		`INSERT INTO customers (tenant_id, phone, first_name, last_name, email, address)
		 VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), 'x@y.test', '12 Lane') RETURNING uuid::text`,
		tn.ID, phone, first, last).Scan(&uuid); err != nil {
		t.Fatal(err)
	}
	return uuid
}

func (e *env) staffToken(t *testing.T, tn testutil.Tenant, email, role string) string {
	t.Helper()
	e.seedStaff(t, tn, email, role)
	tok, err := e.Svc.StaffLogin(e.ctx(tn), email, goodPassword, auth.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	return tok.AccessToken
}

func TestSearchCustomerReturnsOnlyMaskedDetails(t *testing.T) {
	e := newEnv(t, auth.Config{})
	want := e.customerRow(t, e.A, "9876543210", "Asha", "Śah")
	for i, role := range []string{auth.RoleOwner, auth.RoleCounterStaff} {
		tok := e.staffToken(t, e.A, role+"@a.test", role)
		status, _, body := e.call(t, "POST", "a.test", searchPath, tok, map[string]any{"phone": "+91 98765-43210"})
		if status != 200 {
			t.Fatalf("%s: %d %v", role, status, body)
		}
		exact := map[string]any{"uuid": want, "name_masked": "A*** Ś***", "phone_masked": "******3210", "kyc_tier": "none"}
		if len(body) != len(exact) {
			t.Fatalf("%s: body has other fields: %v", role, body)
		}
		for k, v := range exact {
			if body[k] != v {
				t.Fatalf("%s: %s = %v, want %v", role, k, body[k], v)
			}
		}
		if n := e.count(t, `SELECT count(*) FROM audit_logs a JOIN customers c ON c.id = a.entity_id AND c.uuid = $1::uuid
			WHERE a.tenant_id = $2 AND a.action = 'customer_search' AND a.entity = 'customer' AND a.actor_type = 'staff'
			AND a.detail->>'found' = 'true' AND a.detail->>'phone' = '******3210'`, want, e.A.ID); n != i+1 {
			t.Fatalf("%s: audit rows = %d", role, n)
		}
	}
	if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%9876543210%'`); n != 0 {
		t.Fatal("full phone number in the audit log")
	}
}

func TestSearchCustomerMissIsAuditedAndExact(t *testing.T) {
	e := newEnv(t, auth.Config{})
	e.customerRow(t, e.A, "9876543210", "", "")
	tok := e.staffToken(t, e.A, "s@a.test", auth.RoleCounterStaff)
	status, _, body := e.call(t, "POST", "a.test", searchPath, tok, map[string]any{"phone": "9876543211"})
	if status != 404 || errCode(body) != "customer_not_found" {
		t.Fatalf("%d %v", status, body)
	}
	// Part of a number finds nobody.
	status, _, body = e.call(t, "POST", "a.test", searchPath, tok, map[string]any{"phone": "987654321"})
	if status != 400 || errCode(body) != "invalid_phone" {
		t.Fatalf("part of a number: %d %v", status, body)
	}
	if status, _, body = e.call(t, "POST", "a.test", searchPath, tok, map[string]any{}); status != 400 {
		t.Fatalf("no phone: %d %v", status, body)
	}
	if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND action = 'customer_search'
		AND entity_id IS NULL AND detail->>'found' = 'false'`, e.A.ID); n != 1 {
		t.Fatalf("audit rows = %d", n)
	}
}

func TestSearchCustomerStaysInItsTenant(t *testing.T) {
	e := newEnv(t, auth.Config{})
	inB := e.customerRow(t, e.B, "9876543210", "Bina", "")
	tokA := e.staffToken(t, e.A, "s@a.test", auth.RoleOwner)
	status, _, body := e.call(t, "POST", "a.test", searchPath, tokA, map[string]any{"phone": "9876543210"})
	if status != 404 {
		t.Fatalf("shop A sees shop B's customer: %d %v", status, body)
	}
	// Shop A's sign in is worth nothing on shop B's domain.
	if status, _, body = e.call(t, "POST", "b.test", searchPath, tokA, map[string]any{"phone": "9876543210"}); status != 401 {
		t.Fatalf("token of A on B: %d %v", status, body)
	}
	// The same number in both shops is two customers.
	inA := e.customerRow(t, e.A, "9876543210", "Anil", "")
	status, _, body = e.call(t, "POST", "a.test", searchPath, tokA, map[string]any{"phone": "9876543210"})
	if status != 200 || body["uuid"] != inA || inA == inB {
		t.Fatalf("%d %v", status, body)
	}
}

func TestSearchCustomerIsForOwnersAndCounterStaff(t *testing.T) {
	e := newEnv(t, auth.Config{})
	e.customerRow(t, e.A, "9876543210", "", "")
	in := map[string]any{"phone": "9876543210"}
	accountant := e.staffToken(t, e.A, "acc@a.test", auth.RoleAccountant)
	customer := e.loginCustomer(t, e.A, "9876500000").AccessToken
	for name, tok := range map[string]string{"accountant": accountant, "customer": customer} {
		if status, _, body := e.call(t, "POST", "a.test", searchPath, tok, in); status != 403 {
			t.Fatalf("%s: %d %v", name, status, body)
		}
	}
	if status, _, body := e.call(t, "POST", "a.test", searchPath, "", in); status != 401 {
		t.Fatalf("signed out: %d %v", status, body)
	}
	// The service itself refuses too.
	if _, err := e.Svc.SearchCustomer(e.ctx(e.A), auth.Principal{Type: auth.SubjectStaff, Role: auth.RoleAccountant}, "9876543210", auth.Meta{}); err != auth.ErrForbidden {
		t.Fatalf("service: %v", err)
	}
}

func TestSearchCustomerRateLimit(t *testing.T) {
	e := newEnv(t, auth.Config{CustomerSearchPerStaff: 3, RateWindow: 10 * time.Minute, AccessTTL: time.Hour})
	e.customerRow(t, e.A, "9876543210", "", "")
	one := e.staffToken(t, e.A, "one@a.test", auth.RoleCounterStaff)
	two := e.staffToken(t, e.A, "two@a.test", auth.RoleCounterStaff)
	search := func(tok, phone string) (int, string) {
		status, retry, _ := e.call(t, "POST", "a.test", searchPath, tok, map[string]any{"phone": phone})
		return status, retry
	}
	// Hits and misses both count.
	for i, phone := range []string{"9876543210", "9876543211", "9876543212"} {
		if status, _ := search(one, phone); status != 200 && status != 404 {
			t.Fatalf("search %d: %d", i+1, status)
		}
	}
	status, retry := search(one, "9876543210")
	if status != 429 || retry != "600" {
		t.Fatalf("fourth search: %d retry %q", status, retry)
	}
	if n := e.auditCount(t, e.A, "customer_search_blocked"); n != 1 {
		t.Fatalf("blocked audit rows = %d", n)
	}
	if status, _ := search(two, "9876543210"); status != 200 {
		t.Fatalf("another staff member: %d", status)
	}
	e.Clock.Advance(11 * time.Minute)
	if status, _ := search(one, "9876543210"); status != 200 {
		t.Fatalf("after the window: %d", status)
	}
}

func TestSearchCustomerDefaultLimit(t *testing.T) {
	if n := auth.DefaultConfig().CustomerSearchPerStaff; n != 30 {
		t.Fatalf("default limit = %d", n)
	}
}
