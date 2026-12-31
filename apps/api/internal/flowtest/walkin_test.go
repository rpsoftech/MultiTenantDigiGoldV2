package flowtest_test

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// A walk-in customer: staff give the phone and name, the customer reads out the code, only then the account exists.

const addPath = "/v1/counter/customers"

func walkIn(phone, first string) map[string]any {
	return map[string]any{"phone": phone, "first_name": first, "last_name": "Patil"}
}

func customersWithPhone(t *testing.T, e *flowtest.Env, tn testutil.Tenant, phone string) int {
	t.Helper()
	return e.Count(t, `SELECT count(*) FROM customers WHERE tenant_id = $1 AND phone = $2`, tn.ID, phone)
}

// askToAdd sends the first step and returns the request id and the code the customer got.
func askToAdd(t *testing.T, e *flowtest.Env, staff flowtest.Session, phone, first string) (string, string) {
	t.Helper()
	r := e.Call(t, staff, "POST", addPath, "", walkIn(phone, first))
	if r.Status != http.StatusAccepted || r.Str("status") != "code_sent" || r.Str("request_uuid") == "" {
		t.Fatalf("ask to add: %d %v", r.Status, r.Body)
	}
	sent, ok := e.Notify.LastCodeFor(phone)
	if !ok || len(sent.OTP) != 6 {
		t.Fatalf("no code for the new customer: %+v %v", sent, ok)
	}
	return r.Str("request_uuid"), sent.OTP
}

func confirmAdd(t *testing.T, e *flowtest.Env, staff flowtest.Session, id, otp string) flowtest.Resp {
	t.Helper()
	return e.Call(t, staff, "POST", addPath+"/"+id+"/confirm", "", map[string]any{"otp": otp})
}

func wrongCode(good string) string {
	if good == "000000" {
		return "111111"
	}
	return "000000"
}

func matchOf(t *testing.T, r flowtest.Resp) map[string]any {
	t.Helper()
	m, ok := r.Body["customer"].(map[string]any)
	if !ok {
		t.Fatalf("no customer in %d %v", r.Status, r.Body)
	}
	return m
}

func signIn(t *testing.T, e *flowtest.Env, tn testutil.Tenant, phone string) flowtest.Session {
	t.Helper()
	if r := e.CallTenant(t, tn, "", "POST", "/v1/auth/customer/otp/request", "", map[string]any{"phone": phone}); r.Status != 202 {
		t.Fatalf("login request: %d %v", r.Status, r.Body)
	}
	sent, ok := e.Notify.LastCodeFor(phone)
	if !ok || sent.Purpose != notify.PurposeLogin {
		t.Fatalf("no login code: %+v", sent)
	}
	r := e.CallTenant(t, tn, "", "POST", "/v1/auth/customer/otp/verify", "", map[string]any{"phone": phone, "otp": sent.OTP})
	if r.Status != 200 {
		t.Fatalf("login verify: %d %v", r.Status, r.Body)
	}
	sub, _ := r.Body["subject"].(map[string]any)
	id, _ := sub["uuid"].(string)
	if _, isNew := r.Body["is_new_customer"]; isNew {
		t.Fatal("signing in made a second account")
	}
	return flowtest.Session{Tenant: tn, Token: r.Str("access_token"), UUID: id}
}

func TestWalkInCustomerIsAddedCreditedAndSeesTheBalanceAfterSigningIn(t *testing.T) {
	e := flowtest.New(t)
	staff := e.Staff(t, e.A, "s@a.test", auth.RoleCounterStaff)
	const phone = "9812300001"

	id, otp := askToAdd(t, e, staff, phone, "Asha")
	if n := customersWithPhone(t, e, e.A, phone); n != 0 {
		t.Fatalf("%d customers before the code was entered", n)
	}
	r := confirmAdd(t, e, staff, id, otp)
	if r.Status != http.StatusCreated || r.Str("status") != "added" {
		t.Fatalf("confirm: %d %v", r.Status, r.Body)
	}
	m := matchOf(t, r)
	uuid, _ := m["uuid"].(string)
	if m["name_masked"] != "A*** P***" || m["phone_masked"] != "******0001" || m["kyc_tier"] != "none" || uuid == "" {
		t.Fatalf("customer: %v", m)
	}
	if r.Header.Get("Cache-Control") != "no-store" {
		t.Error("the answer may be cached")
	}
	if n := e.Count(t, `SELECT count(*) FROM customers WHERE uuid = $1::uuid AND first_name = 'Asha' AND last_name = 'Patil'`, uuid); n != 1 {
		t.Fatal("name not stored")
	}

	cr := e.Call(t, staff, "POST", "/v1/counter/credits", flowtest.Key("walkin"),
		map[string]any{"customer_uuid": uuid, "metal": "gold", "amount_paise": 600_000, "discount_paise": 0})
	if cr.Status != 201 {
		t.Fatalf("credit: %d %v", cr.Status, cr.Body)
	}
	code, _ := e.Notify.LastCodeFor(phone)
	if cf := e.Call(t, staff, "POST", "/v1/counter/credits/"+cr.Str("uuid")+"/confirm", "", map[string]any{"otp": code.OTP}); cf.Status != 200 {
		t.Fatalf("confirm credit: %d %v", cf.Status, cf.Body)
	}

	cust := signIn(t, e, e.A, phone)
	if cust.UUID != uuid {
		t.Fatalf("signed in as %s, added %s", cust.UUID, uuid)
	}
	if b := e.Call(t, cust, "GET", "/v1/wallet/balance", "", nil); b.Status != 200 || b.Int("gold_mg") != 1000 {
		t.Fatalf("balance: %d %v", b.Status, b.Body)
	}

	// The audit names the staff member and the customer, and no phone number.
	staffID := staff.Principal.StaffID
	if n := e.Count(t, `SELECT count(*) FROM audit_logs a JOIN customers c ON c.id = a.entity_id
		WHERE a.tenant_id = $1 AND a.action = 'counter_customer_added' AND a.entity = 'customer' AND a.actor_type = 'staff'
		  AND a.actor_id = $2 AND c.uuid = $3::uuid AND a.detail::jsonb ->> 'customer' = $3::text`, e.A.ID, staffID, uuid); n != 1 {
		t.Fatalf("%d audit rows of the added customer", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action LIKE 'counter_customer%'
		AND (detail::text LIKE '%' || $1 || '%' OR detail::text LIKE '%' || $2 || '%' OR detail::text LIKE '%0001%' OR detail::text LIKE '%Asha%')`,
		phone, otp); n != 0 {
		t.Fatal("phone, name or code in the audit")
	}
	// The code is used up.
	if r := confirmAdd(t, e, staff, id, otp); r.Status != http.StatusGone {
		t.Errorf("code used twice: %d %v", r.Status, r.Body)
	}
}

func TestWalkInExistingPhoneReturnsThatCustomerAndChangesNothing(t *testing.T) {
	e := flowtest.New(t)
	staff := e.Staff(t, e.A, "s@a.test", auth.RoleOwner)
	cust := e.Customer(t, e.A, "9812300002")
	before := e.Notify.CodeCount(notify.PurposeCounterCustomer) + e.Notify.CodeCount(notify.PurposeLogin)

	r := e.Call(t, staff, "POST", addPath, "", walkIn("+91 98123-00002", "Somebody"))
	if r.Status != 200 || r.Str("status") != "existing" || matchOf(t, r)["uuid"] != cust.UUID || matchOf(t, r)["name_masked"] != "" {
		t.Fatalf("existing: %d %v", r.Status, r.Body)
	}
	if n := e.Notify.CodeCount(notify.PurposeCounterCustomer) + e.Notify.CodeCount(notify.PurposeLogin); n != before {
		t.Fatal("a code was sent for an existing customer")
	}
	if n := e.Count(t, `SELECT count(*) FROM customers WHERE phone = '9812300002' AND first_name IS NULL AND last_name IS NULL`); n != 1 {
		t.Fatal("the existing customer was changed")
	}
	// It is a customer search: same audit entry, same limit.
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'customer_search' AND actor_id = $1`, staff.Principal.StaffID); n != 1 {
		t.Fatalf("%d search audit rows", n)
	}
}

func TestWalkInSharesTheSearchLimit(t *testing.T) {
	e := flowtest.New(t)
	staff := e.Staff(t, e.A, "s@a.test", auth.RoleCounterStaff)
	e.Customer(t, e.A, "9812300003")
	for i := range 30 {
		if r := e.Call(t, staff, "POST", "/v1/admin/customers/search", "", map[string]any{"phone": "9812300003"}); r.Status != 200 {
			t.Fatalf("search %d: %d", i, r.Status)
		}
	}
	for _, phone := range []string{"9812300003", "9812300004"} {
		r := e.Call(t, staff, "POST", addPath, "", walkIn(phone, "Asha"))
		if r.Status != 429 || r.ErrCode() != "rate_limited" || r.Header.Get("Retry-After") == "" {
			t.Fatalf("%s after the search limit: %d %v", phone, r.Status, r.Body)
		}
	}
	if e.Notify.CodeCount(notify.PurposeCounterCustomer) != 0 {
		t.Fatal("a code was sent over the limit")
	}
}

func TestWalkInCodesToOnePhoneAreLimited(t *testing.T) {
	e := flowtest.New(t)
	staff := e.Staff(t, e.A, "s@a.test", auth.RoleOwner)
	const phone = "9812300005"
	askToAdd(t, e, staff, phone, "Asha")
	if r := e.Call(t, staff, "POST", addPath, "", walkIn(phone, "Asha")); r.Status != 429 {
		t.Fatalf("resend at once: %d %v", r.Status, r.Body)
	}
	for range 4 {
		e.Clock.Advance(31 * time.Second)
		askToAdd(t, e, staff, phone, "Asha")
	}
	e.Clock.Advance(31 * time.Second)
	if r := e.Call(t, staff, "POST", addPath, "", walkIn(phone, "Asha")); r.Status != 429 {
		t.Fatalf("sixth code in the window: %d %v", r.Status, r.Body)
	}
	if n := e.Notify.CodeCount(notify.PurposeCounterCustomer); n != 5 {
		t.Fatalf("%d codes sent", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'counter_customer_blocked'`); n != 2 {
		t.Fatalf("%d refusals audited", n)
	}
}

func TestWalkInAddedTwiceAtOnceGivesOneCustomer(t *testing.T) {
	e := flowtest.New(t)
	staff := e.Staff(t, e.A, "s@a.test", auth.RoleOwner)
	const phone = "9812300006"
	first, firstCode := askToAdd(t, e, staff, phone, "Asha")
	e.Clock.Advance(31 * time.Second)
	second, secondCode := askToAdd(t, e, staff, phone, "Usha")

	calls := [][2]string{{first, firstCode}, {second, secondCode}, {first, firstCode}, {second, secondCode}}
	out := make([]flowtest.Resp, len(calls))
	errs := make([]error, len(calls))
	var wg sync.WaitGroup
	for i, c := range calls {
		wg.Go(func() {
			out[i], errs[i] = e.TryCall(staff, "POST", addPath+"/"+c[0]+"/confirm", "", map[string]any{"otp": c[1]})
		})
	}
	wg.Wait()
	var added int
	ids := map[any]bool{}
	for i, r := range out {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		switch r.Status {
		case 201, 200:
			if r.Status == 201 {
				added++
			}
			ids[matchOf(t, r)["uuid"]] = true
		case 410: // the request was used up by its twin
		default:
			t.Fatalf("call %d: %d %v", i, r.Status, r.Body)
		}
	}
	if added != 1 || len(ids) != 1 || customersWithPhone(t, e, e.A, phone) != 1 {
		t.Fatalf("added %d, accounts %v, rows %d", added, ids, customersWithPhone(t, e, e.A, phone))
	}
}

func TestWalkInAfterTheCustomerSignedInKeepsTheAccount(t *testing.T) {
	e := flowtest.New(t)
	staff := e.Staff(t, e.A, "s@a.test", auth.RoleOwner)
	const phone = "9812300007"
	id, otp := askToAdd(t, e, staff, phone, "Asha")
	cust := e.Customer(t, e.A, phone) // signed up on the website while the code was on its way
	r := confirmAdd(t, e, staff, id, otp)
	if r.Status != 200 || r.Str("status") != "existing" || matchOf(t, r)["uuid"] != cust.UUID || matchOf(t, r)["name_masked"] != "" {
		t.Fatalf("confirm: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM customers WHERE phone = $1 AND first_name IS NULL`, phone); n != 1 {
		t.Fatal("the account was changed")
	}
}

func TestWalkInWrongLockedAndUnusedCodesCreateNoAccount(t *testing.T) {
	e := flowtest.New(t)
	staff := e.Staff(t, e.A, "s@a.test", auth.RoleOwner)

	const locked = "9812300008"
	id, otp := askToAdd(t, e, staff, locked, "Asha")
	for i := range 4 {
		if r := confirmAdd(t, e, staff, id, wrongCode(otp)); r.Status != 422 || r.ErrCode() != "invalid_otp" {
			t.Fatalf("wrong %d: %d %v", i, r.Status, r.Body)
		}
	}
	for _, code := range []string{wrongCode(otp), otp} {
		if r := confirmAdd(t, e, staff, id, code); r.Status != 429 || r.ErrCode() != "otp_locked" {
			t.Fatalf("locked: %d %v", r.Status, r.Body)
		}
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'counter_customer_wrong_code'`); n != 5 {
		t.Errorf("%d wrong codes audited", n)
	}

	const late = "9812300009"
	id, otp = askToAdd(t, e, staff, late, "Asha")
	e.Clock.Advance(5*time.Minute + time.Second)
	if r := confirmAdd(t, e, staff, id, otp); r.Status != 410 || r.ErrCode() != "otp_expired" {
		t.Fatalf("expired: %d %v", r.Status, r.Body)
	}
	if r := confirmAdd(t, e, staff, "00000000-0000-4000-8000-000000000000", otp); r.Status != 410 {
		t.Fatalf("unknown request: %d %v", r.Status, r.Body)
	}
	for _, phone := range []string{locked, late} {
		if n := customersWithPhone(t, e, e.A, phone); n != 0 {
			t.Fatalf("%d accounts for %s", n, phone)
		}
	}
}

func TestWalkInCodeWorksForNothingElseAndOtherCodesNotForIt(t *testing.T) {
	e := flowtest.New(t)
	staff := e.Staff(t, e.A, "s@a.test", auth.RoleOwner)
	cust := e.Customer(t, e.A, "9812300010")
	e.Fund(t, staff, cust, "gold", 600_000)
	wd := e.Call(t, cust, "POST", "/v1/withdrawals", flowtest.Key("wd"),
		map[string]any{"metal": "gold", "quantity_mg": 100, "payout_type": "coin"})
	wdCode := wd.Str("otp")
	if wd.Status != 201 || wdCode == "" {
		t.Fatalf("withdrawal: %d %v", wd.Status, wd.Body)
	}
	if r := e.Call(t, staff, "POST", "/v1/withdrawals/"+wd.Str("uuid")+"/accept", flowtest.Key("acc"), nil); r.Status != 200 {
		t.Fatalf("accept: %d %v", r.Status, r.Body)
	}

	const phone = "9812300011"
	id, otp := askToAdd(t, e, staff, phone, "Asha")
	e.Clock.Advance(31 * time.Second)
	if r := e.CallTenant(t, e.A, "", "POST", "/v1/auth/customer/otp/request", "", map[string]any{"phone": phone}); r.Status != 202 {
		t.Fatalf("login request: %d %v", r.Status, r.Body)
	}
	login, _ := e.Notify.LastCodeFor(phone)
	if otp == login.OTP || otp == wdCode {
		t.Skip("two random codes are equal")
	}
	if r := e.CallTenant(t, e.A, "", "POST", "/v1/auth/customer/otp/verify", "", map[string]any{"phone": phone, "otp": otp}); r.Status != 401 {
		t.Errorf("walk-in code signed in: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, staff, "POST", "/v1/withdrawals/"+wd.Str("uuid")+"/complete", flowtest.Key("done"), map[string]any{"otp": otp}); r.Status == 200 {
		t.Error("walk-in code completed a withdrawal")
	}
	for name, code := range map[string]string{"login": login.OTP, "withdrawal": wdCode} {
		if r := confirmAdd(t, e, staff, id, code); r.Status != 422 {
			t.Errorf("%s code confirmed a walk-in: %d %v", name, r.Status, r.Body)
		}
	}
	if n := customersWithPhone(t, e, e.A, phone); n != 0 {
		t.Fatalf("%d accounts", n)
	}
}

func TestWalkInRolesAndShopStatus(t *testing.T) {
	e := flowtest.New(t)
	owner := e.Staff(t, e.A, "o@a.test", auth.RoleOwner)
	acct := e.Staff(t, e.A, "acc@a.test", auth.RoleAccountant)
	cust := e.Customer(t, e.A, "9812300012")
	const phone = "9812300013"
	id, otp := askToAdd(t, e, owner, phone, "Asha")

	for name, s := range map[string]flowtest.Session{"accountant": acct, "customer": cust} {
		if r := e.Call(t, s, "POST", addPath, "", walkIn("9812300014", "Asha")); r.Status != 403 {
			t.Errorf("%s asks: %d", name, r.Status)
		}
		if r := confirmAdd(t, e, s, id, otp); r.Status != 403 {
			t.Errorf("%s confirms: %d", name, r.Status)
		}
	}
	if r := e.CallTenant(t, e.A, "", "POST", addPath, "", walkIn("9812300014", "Asha")); r.Status != 401 {
		t.Errorf("anonymous: %d", r.Status)
	}
	for name, body := range map[string]map[string]any{
		"no phone":      {"first_name": "Asha"},
		"bad phone":     walkIn("12345", "Asha"),
		"no name":       {"phone": "9812300014"},
		"name too long": walkIn("9812300014", strings.Repeat("a", 101)),
	} {
		if r := e.Call(t, owner, "POST", addPath, "", body); r.Status != 400 {
			t.Errorf("%s: %d %v", name, r.Status, r.Body)
		}
	}

	setStatus := func(status string) {
		t.Helper()
		if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE tenants SET status = $2::text::tenant_status_t WHERE id = $1`, e.A.ID, status); err != nil {
			t.Fatal(err)
		}
		// A fresh resolver, so no cached status is served.
		e.App = appWith(t, e, func(d *server.Deps) { d.Resolver = &tenancy.Resolver{Store: tenancy.PGStore{Pool: e.DB.App}} })
	}
	for status, want := range map[string]string{"lapsed": "tenant_lapsed", "suspended": "tenant_suspended"} {
		setStatus(status)
		if r := e.Call(t, owner, "POST", addPath, "", walkIn("9812300014", "Asha")); r.Status != 403 || r.ErrCode() != want {
			t.Errorf("%s shop asks: %d %v", status, r.Status, r.Body)
		}
		if r := confirmAdd(t, e, owner, id, otp); r.Status != 403 || r.ErrCode() != want {
			t.Errorf("%s shop confirms: %d %v", status, r.Status, r.Body)
		}
	}
	if n := customersWithPhone(t, e, e.A, phone) + customersWithPhone(t, e, e.A, "9812300014"); n != 0 {
		t.Fatalf("%d accounts", n)
	}
}

func TestWalkInStaysInItsShop(t *testing.T) {
	e := flowtest.New(t)
	sa := e.Staff(t, e.A, "s@a.test", auth.RoleOwner)
	sb := e.Staff(t, e.B, "s@b.test", auth.RoleOwner)
	const phone = "9812300015"
	inA := e.Customer(t, e.A, phone)
	id, otp := askToAdd(t, e, sb, phone, "Asha") // another shop has the number: it is new here
	if r := confirmAdd(t, e, sa, id, otp); r.Status != 410 {
		t.Fatalf("shop A confirms shop B's request: %d %v", r.Status, r.Body)
	}
	r := confirmAdd(t, e, sb, id, otp)
	if r.Status != 201 || matchOf(t, r)["uuid"] == inA.UUID {
		t.Fatalf("confirm: %d %v", r.Status, r.Body)
	}
}

func TestWalkInCodeThatCannotBeSentIsDropped(t *testing.T) {
	e := flowtest.New(t)
	staff := e.Staff(t, e.A, "s@a.test", auth.RoleOwner)
	e.Notify.FailOTP = errors.New("provider down")
	r := e.Call(t, staff, "POST", addPath, "", walkIn("9812300016", "Asha"))
	if r.Status != http.StatusAccepted {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	e.Events.Settle(t)
	if n := e.Count(t, `SELECT count(*) FROM events WHERE failed_at IS NOT NULL AND event_type = 'otp.counter_customer'`); n != 1 {
		t.Fatalf("%d failed delivery events", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'counter_customer_send_failed'`); n != 1 {
		t.Fatalf("%d audit rows of the failure", n)
	}
	if r := confirmAdd(t, e, staff, r.Str("request_uuid"), "123456"); r.Status != 410 {
		t.Fatalf("a request whose code never left is still open: %d %v", r.Status, r.Body)
	}
}

func TestWalkInByAnImpersonatingOperatorIsAuditedAsOne(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	token, _ := impersonate(t, e, god, e.A)
	const phone = "9812300017"
	r := e.CallTenant(t, e.A, token, "POST", addPath, "", walkIn(phone, "Asha"))
	if r.Status != http.StatusAccepted {
		t.Fatalf("ask: %d %v", r.Status, r.Body)
	}
	sent, _ := e.Notify.LastCodeFor(phone)
	if r := e.CallTenant(t, e.A, token, "POST", addPath+"/"+r.Str("request_uuid")+"/confirm", "", map[string]any{"otp": sent.OTP}); r.Status != 201 {
		t.Fatalf("confirm: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'counter_customer_added' AND actor_type = 'god_impersonation'
		AND actor_id = $1 AND impersonated_tenant_id = $2`, god.id, e.A.ID); n != 1 {
		t.Fatalf("%d rows name the impersonator", n)
	}
}

// The unique key, not only a look before, decides two adds that run at the same time: the second transaction is made
// to start while the first one's row is not committed yet.
func TestWalkInTwoTransactionsAddingOnePhoneGiveOneAccount(t *testing.T) {
	e := flowtest.New(t)
	ctx := e.Ctx(e.A)
	const phone = "9812300018"
	type result struct {
		c   auth.AddedCustomer
		err error
	}
	second := make(chan result, 1)
	var first auth.AddedCustomer
	err := e.DB.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if first, err = e.Auth.AddCustomer(ctx, tx, phone, "Asha", ""); err != nil {
			return err
		}
		go func() {
			var r result
			r.err = e.DB.App.WithTenantTx(e.Ctx(e.A), func(ctx context.Context, tx pgx.Tx) error {
				var err error
				r.c, err = e.Auth.AddCustomer(ctx, tx, phone, "Usha", "")
				return err
			})
			second <- r
		}()
		select {
		case r := <-second:
			t.Errorf("the second add did not wait for the first: %+v %v", r.c, r.err)
			second <- r
		case <-time.After(500 * time.Millisecond):
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	r := <-second
	if r.err != nil || !first.Created || r.c.Created || r.c.ID != first.ID || r.c.Match.NameMasked != "A***" {
		t.Fatalf("first %+v, second %+v %v", first, r.c, r.err)
	}
}

func TestWalkInCodesOfOneShopAreLimited(t *testing.T) {
	e := flowtest.New(t)
	svc, err := auth.NewService(e.DB.App, e.Events.Dispatcher, auth.Config{Secret: flowtest.Secret, CustomerAddPerShop: 2}, flowtest.Quiet)
	if err != nil {
		t.Fatal(err)
	}
	svc.Now = e.Clock.Now
	allow := func(tn testutil.Tenant, phone string) error {
		return e.DB.App.WithTenantTx(e.Ctx(tn), func(ctx context.Context, tx pgx.Tx) error {
			return svc.AllowCustomerCode(ctx, tx, phone)
		})
	}
	for _, phone := range []string{"9812300019", "9812300020"} {
		if err := allow(e.A, phone); err != nil {
			t.Fatal(err)
		}
	}
	var limited *auth.RateLimitedError
	if err := allow(e.A, "9812300021"); !errors.As(err, &limited) || limited.RetryAfter <= 0 {
		t.Fatalf("third code of the shop: %v", err)
	}
	if err := allow(e.B, "9812300021"); err != nil {
		t.Fatalf("another shop: %v", err)
	}
}
