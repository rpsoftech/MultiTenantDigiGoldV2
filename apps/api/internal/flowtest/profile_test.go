package flowtest

import (
	"context"
	"strings"
	"testing"
)

func TestCustomerProfileIsPrintedOnTheInvoice(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	cust, other := e.Customer(t, e.A, "9876500901"), e.Customer(t, e.A, "9876500902")

	// Without a name there is no invoice, so no number is used up.
	txn := w.buy(t, cust, 103_000)
	if r := w.issue(t, cust, txn); r.Status != 409 || r.ErrCode() != "profile_incomplete" {
		t.Errorf("invoice without a name: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM invoices`); n != 0 {
		t.Errorf("%d invoices issued to nobody", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM invoice_counters`); n != 0 {
		t.Errorf("%d number series started by a refused invoice", n)
	}

	profile := map[string]any{"first_name": "Asha", "last_name": "Patil", "address": "12 Lake Road, Pune 411001", "email": "asha@example.com"}
	if r := e.Call(t, cust, "PUT", "/v1/profile", "", profile); r.Status != 200 {
		t.Fatalf("save profile: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, cust, "GET", "/v1/profile", "", nil); r.Status != 200 || r.Str("first_name") != "Asha" || r.Str("address") != "12 Lake Road, Pune 411001" {
		t.Errorf("read profile: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, other, "GET", "/v1/profile", "", nil); r.Status != 200 || r.Str("first_name") != "" {
		t.Errorf("another customer sees the profile: %d %v", r.Status, r.Body)
	}
	for name, bad := range map[string]map[string]any{
		"no name":   {"first_name": " ", "address": "x"},
		"bad email": {"first_name": "Asha", "address": "x", "email": "not an address"},
	} {
		if r := e.Call(t, cust, "PUT", "/v1/profile", "", bad); r.Status != 400 {
			t.Errorf("%s: %d %v", name, r.Status, r.Body)
		}
	}

	r := w.issue(t, cust, txn)
	if r.Status != 201 {
		t.Fatalf("invoice: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM invoices WHERE buyer_name = 'Asha Patil' AND buyer_address = '12 Lake Road, Pune 411001'`); n != 1 {
		t.Errorf("the invoice does not name its buyer: %v", r.Body)
	}
	// A later change does not touch an issued invoice. Seeded customers are verified, which locks the name, so this one
	// is not.
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE customers SET kyc_tier = 'none' WHERE uuid = $1::uuid`, cust.UUID); err != nil {
		t.Fatal(err)
	}
	profile["first_name"] = "Usha"
	if r := e.Call(t, cust, "PUT", "/v1/profile", "", profile); r.Status != 200 {
		t.Fatalf("rename: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM invoices WHERE buyer_name = 'Asha Patil'`); n != 1 {
		t.Error("an issued invoice changed")
	}
}

func TestCustomerProfileValuesAndCallers(t *testing.T) {
	e := New(t)
	cust := e.Customer(t, e.A, "9876500911")
	// The same phone at another shop is another customer.
	twin := e.Customer(t, e.B, "9876500911")

	r := e.Call(t, cust, "PUT", "/v1/profile", "", map[string]any{"first_name": "  Asha ", "address": "12 Lake Road,\n  Pune", "email": " asha@example.com "})
	if r.Status != 200 || r.Str("first_name") != "Asha" || r.Str("address") != "12 Lake Road, Pune" || r.Str("email") != "asha@example.com" || r.Str("last_name") != "" {
		t.Fatalf("save: %d %v", r.Status, r.Body)
	}
	if got := e.Call(t, twin, "GET", "/v1/profile", "", nil); got.Status != 200 || got.Str("first_name") != "" {
		t.Errorf("another shop sees the profile: %d %v", got.Status, got.Body)
	}
	// A value that is left out is cleared.
	e.Call(t, cust, "PUT", "/v1/profile", "", map[string]any{"first_name": "Asha"})
	if n := e.Count(t, `SELECT count(*) FROM customers WHERE uuid = $1::uuid AND first_name = 'Asha' AND address IS NULL AND email IS NULL`, cust.UUID); n != 1 {
		t.Error("the values left out were kept")
	}
	for name, bad := range map[string]map[string]any{
		"long name":        {"first_name": strings.Repeat("a", 101)},
		"long address":     {"first_name": "Asha", "address": strings.Repeat("a", 501)},
		"control letter":   {"first_name": "As\x00ha"},
		"name with email":  {"first_name": "Asha", "email": "Asha <asha@example.com>"},
		"no first name":    {"last_name": "Patil"},
		"two email values": {"first_name": "Asha", "email": "a@example.com, b@example.com"},
	} {
		if got := e.Call(t, cust, "PUT", "/v1/profile", "", bad); got.Status != 400 || got.ErrCode() != "bad_request" {
			t.Errorf("%s: %d %v", name, got.Status, got.Body)
		}
	}
	staff := e.Staff(t, e.A, "o@a.test", "owner")
	if got := e.Call(t, staff, "GET", "/v1/profile", "", nil); got.Status != 403 {
		t.Errorf("staff on the customer route: %d", got.Status)
	}
	if got := e.CallTenant(t, e.A, "", "GET", "/v1/profile", "", nil); got.Status != 401 {
		t.Errorf("without sign in: %d", got.Status)
	}
	if got := e.CallTenant(t, e.B, cust.Token, "PUT", "/v1/profile", "", map[string]any{"first_name": "X"}); got.Status != 401 {
		t.Errorf("a token on another shop: %d", got.Status)
	}
}
