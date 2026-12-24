package flowtest

import (
	"context"
	"testing"
	"time"
)

// A lapsed shop is read only, but its people can sign in and take their data out.
func TestLapsedShopCanSignInAndExport(t *testing.T) {
	w := newExportWorld(t)
	waiting := w.request(t, Key("x"))
	if waiting.Status != 202 {
		t.Fatalf("request while active: %d %v", waiting.Status, waiting.Body)
	}
	setShopStatus(t, w.e, w.e.A, "lapsed")

	in := w.e.CallTenant(t, w.e.A, "", "POST", "/v1/auth/staff/login", "", map[string]any{"email": "owner@a.test", "password": Password})
	if in.Status != 200 {
		t.Errorf("staff sign in: %d %v", in.Status, in.Body)
	} else if r := w.e.CallTenant(t, w.e.A, "", "POST", "/v1/auth/refresh", "", map[string]any{"refresh_token": in.Str("refresh_token")}); r.Status != 200 {
		t.Errorf("token refresh: %d %v", r.Status, r.Body)
	}
	// Past the resend wait of the sign in that built the world.
	w.e.Clock.Advance(2 * time.Minute)
	if r := w.e.CallTenant(t, w.e.A, "", "POST", "/v1/auth/customer/otp/request", "", map[string]any{"phone": w.phoneA}); r.Status >= 300 {
		t.Errorf("customer code: %d %v", r.Status, r.Body)
	}

	w.tick(t)
	id := waiting.Str("uuid")
	if r := w.e.Call(t, w.ownerA, "GET", "/v1/admin/exports/"+id, "", nil); r.Str("status") != "completed" {
		t.Errorf("the export that was waiting is %q", r.Str("status"))
	}
	if r := w.e.Call(t, w.ownerA, "POST", "/v1/admin/exports/"+id+"/link", "", nil); r.Status != 200 {
		t.Errorf("download link: %d %v", r.Status, r.Body)
	}
	if r := w.request(t, Key("y")); r.Status != 202 {
		t.Errorf("new export: %d %v", r.Status, r.Body)
	}

	// Everything else stays read only.
	if r := w.e.Call(t, w.custA, "POST", "/v1/withdrawals", Key("w"), wd("gold", 100, "coin")); r.Status != 403 || r.ErrCode() != "tenant_lapsed" {
		t.Errorf("a lapsed shop took a withdrawal: %d %v", r.Status, r.Body)
	}
}

// Signing in must not register anyone: a new account is a write.
func TestLapsedShopTakesNoNewCustomer(t *testing.T) {
	e := New(t)
	e.Customer(t, e.A, "9800000011")
	setShopStatus(t, e, e.A, "lapsed")

	verify := func(phone string) Resp {
		t.Helper()
		if r := e.CallTenant(t, e.A, "", "POST", "/v1/auth/customer/otp/request", "", map[string]any{"phone": phone}); r.Status != 202 {
			t.Fatalf("code for %s: %d %v", phone, r.Status, r.Body)
		}
		return e.CallTenant(t, e.A, "", "POST", "/v1/auth/customer/otp/verify", "", map[string]any{"phone": phone, "otp": lastCode(t, e, phone)})
	}
	// Past the resend wait of the sign in above.
	e.Clock.Advance(time.Hour)
	if r := verify("9800000011"); r.Status != 200 || r.Str("access_token") == "" {
		t.Errorf("existing customer: %d %v", r.Status, r.Body)
	}
	if r := verify("9800000099"); r.Status != 403 || r.ErrCode() != "tenant_lapsed" {
		t.Errorf("new customer: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM customers WHERE tenant_id = $1`, e.A.ID); n != 1 {
		t.Errorf("%d customers, want 1", n)
	}
}

// The export date ends the writes of the export routes and the nightly export. Signing in still works.
func TestLapsedShopExportEndsAtTheExportDate(t *testing.T) {
	w := newExportWorld(t)
	done := w.request(t, Key("x"))
	w.tick(t)
	set := func(until string) {
		t.Helper()
		if _, err := w.e.DB.Admin.Exec(context.Background(), `UPDATE tenants SET export_until = $2::text::date WHERE id = $1`, w.e.A.ID, until); err != nil {
			t.Fatal(err)
		}
		setShopStatus(t, w.e, w.e.A, "lapsed")
	}
	nightly := func() int {
		t.Helper()
		return w.e.Count(t, `SELECT count(*) FROM tenant_exports WHERE tenant_id = $1 AND kind = 'nightly'`, w.e.A.ID)
	}
	link := "/v1/admin/exports/" + done.Str("uuid") + "/link"

	set("2020-01-01")
	before := nightly()
	w.e.Clock.Advance(24 * time.Hour)
	w.tick(t)
	if n := nightly(); n != before {
		t.Errorf("%d nightly exports after the date, want %d", n, before)
	}
	for name, r := range map[string]Resp{
		"new export":    w.request(t, Key("y")),
		"download link": w.e.Call(t, w.ownerA, "POST", link, "", nil),
	} {
		if r.Status != 403 || r.ErrCode() != "tenant_lapsed" {
			t.Errorf("%s after the date: %d %v", name, r.Status, r.Body)
		}
	}
	if r := w.e.CallTenant(t, w.e.A, "", "POST", "/v1/auth/staff/login", "", map[string]any{"email": "owner@a.test", "password": Password}); r.Status != 200 {
		t.Errorf("staff sign in: %d %v", r.Status, r.Body)
	}

	set("2099-01-01")
	w.e.Clock.Advance(24 * time.Hour)
	w.tick(t)
	if n := nightly(); n != before+1 {
		t.Errorf("%d nightly exports inside the date, want %d", n, before+1)
	}
}

func lastCode(t *testing.T, e *Env, phone string) string {
	t.Helper()
	sent, ok := e.Notify.LastCodeFor(phone)
	if !ok {
		t.Fatal("no login code was delivered")
	}
	return sent.OTP
}
