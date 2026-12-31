package flowtest

import (
	"context"
	"encoding/csv"
	"io"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/withdrawal"
)

// wednesday is noon in India on Wednesday 13 May 2026.
func wednesday() time.Time { return time.Date(2026, 5, 13, 12, 0, 0, 0, istZone) }

func (e *Env) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	tag, err := e.DB.Admin.Exec(context.Background(), sql, args...)
	if err != nil {
		t.Fatal(err)
	}
	if tag.RowsAffected() == 0 {
		t.Fatalf("no row changed: %s", sql)
	}
}

func obj(m map[string]any, path ...string) map[string]any {
	for _, k := range path {
		m, _ = m[k].(map[string]any)
	}
	return m
}

func n(m map[string]any, k string) int64 { f, _ := m[k].(float64); return int64(f) }

func TestAdminReadsNeedTheRightRole(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	acc := e.Staff(t, e.A, "acc@a.test", auth.RoleAccountant)
	counter := e.Staff(t, e.A, "counter@a.test", auth.RoleCounterStaff)
	cust := e.Customer(t, e.A, "9876520001")
	other := e.Staff(t, e.B, "owner@b.test", auth.RoleOwner)
	for path, allowed := range map[string]map[string]bool{
		"/v1/admin/metrics": {"owner": true, "acc": true},
		"/v1/admin/transactions/export?from=2026-01-01&to=2026-01-02": {"owner": true, "acc": true},
		"/v1/admin/sips":         {"owner": true, "acc": true},
		"/v1/admin/sips/summary": {"owner": true, "acc": true},
		"/v1/admin/withdrawals":  {"owner": true, "acc": true, "counter": true},
		"/v1/admin/staff":        {"owner": true},
	} {
		for who, s := range map[string]Session{"owner": owner, "acc": acc, "counter": counter, "customer": cust} {
			want := 403
			if allowed[who] {
				want = 200
			}
			if r := e.Call(t, s, "GET", path, "", nil); r.Status != want {
				t.Errorf("%s as %s: %d, want %d", path, who, r.Status, want)
			}
		}
		if r := e.CallTenant(t, e.A, "", "GET", path, "", nil); r.Status != 401 {
			t.Errorf("%s with no token: %d", path, r.Status)
		}
		// Another shop's owner token is not a sign in here.
		if r := e.CallTenant(t, e.A, other.Token, "GET", path, "", nil); r.Status != 401 {
			t.Errorf("%s with another tenant's token: %d", path, r.Status)
		}
	}
}

// csvExport reads the export as rows keyed by column name.
func csvExport(t *testing.T, e *Env, s Session, from, to string) []map[string]string {
	t.Helper()
	req := httptest.NewRequest("GET", "/v1/admin/transactions/export?from="+from+"&to="+to, nil)
	req.Host = s.Tenant.Domain
	req.Header.Set("Authorization", "Bearer "+s.Token)
	resp, err := e.App.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/csv") ||
		!strings.Contains(resp.Header.Get("Content-Disposition"), "attachment") || resp.Header.Get("Cache-Control") != "no-store" {
		t.Fatalf("export: %d %v %s", resp.StatusCode, resp.Header, raw)
	}
	recs, err := csv.NewReader(strings.NewReader(string(raw))).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]string
	for _, rec := range recs[1:] {
		m := map[string]string{}
		for i, h := range recs[0] {
			m[h] = rec[i]
		}
		out = append(out, m)
	}
	return out
}

func TestMetricsAndExportCountISTPeriods(t *testing.T) {
	e := New(t)
	e.Clock.Set(wednesday())
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	cust := e.Customer(t, e.A, "9876520002")
	other := e.Staff(t, e.B, "owner@b.test", auth.RoleOwner)
	e.exec(t, `UPDATE customers SET first_name = '=HYPERLINK("x")' WHERE uuid = $1::uuid`, cust.UUID)

	// One counter buy at each instant: just inside and just outside every period.
	at := []time.Time{
		time.Date(2026, 5, 13, 0, 10, 0, 0, istZone),  // today, still yesterday in UTC
		time.Date(2026, 5, 12, 23, 50, 0, 0, istZone), // this week
		time.Date(2026, 5, 11, 0, 5, 0, 0, istZone),   // Monday: first of this week
		time.Date(2026, 5, 10, 23, 55, 0, 0, istZone), // Sunday: this month only
		time.Date(2026, 4, 30, 23, 55, 0, 0, istZone), // this year only
		time.Date(2025, 12, 31, 23, 55, 0, 0, istZone),
	}
	var mg int64
	for i, when := range at {
		mg = e.Fund(t, owner, cust, "gold", RatePaiseG)
		e.exec(t, `UPDATE transactions SET created_at = $1, note = $2 WHERE created_at = (SELECT max(created_at) FROM transactions) AND tenant_id = $3`,
			when, "n"+string(rune('0'+i)), e.A.ID)
		e.Clock.Advance(time.Second)
	}
	// The buy just before midnight yesterday is reversed: it counts as reversed and adds nothing.
	e.exec(t, `INSERT INTO ledger_entries (tenant_id, wallet_id, transaction_id, metal, quantity_mg, amount_paise, reverses_entry_id)
		SELECT l.tenant_id, l.wallet_id, l.transaction_id, l.metal, -l.quantity_mg, -l.amount_paise, l.id FROM ledger_entries l
		JOIN transactions t ON t.id = l.transaction_id WHERE t.note = 'n1'`)

	r := e.Call(t, owner, "GET", "/v1/admin/metrics", "", nil)
	if r.Status != 200 {
		t.Fatalf("metrics: %d %v", r.Status, r.Body)
	}
	for period, want := range map[string]int64{"today": 1, "week": 2, "month": 3, "year": 4} {
		p := obj(r.Body, period, "purchases")
		if n(p, "count") != want || n(p, "gold_mg") != want*mg || n(p, "amount_paise") != want*RatePaiseG || n(p, "silver_mg") != 0 {
			t.Errorf("%s purchases %v, want %d", period, p, want)
		}
	}
	week := list(t, Resp{Body: obj(r.Body, "week")}, "by_type")
	if len(week) != 1 || week[0]["type"] != "buy_counter" || n(week[0], "reversed_count") != 1 {
		t.Errorf("week by type %v", week)
	}

	// Both ends of the range are IST days.
	rows := csvExport(t, e, owner, "2026-05-11", "2026-05-12")
	if len(rows) != 2 || rows[0]["note"] != "n2" || rows[1]["note"] != "n1" || rows[1]["reversed"] != "true" || rows[0]["reversed"] != "false" {
		t.Fatalf("rows %v", rows)
	}
	if rows[0]["customer_uuid"] != cust.UUID || rows[0]["customer_phone"] != "9876520002" || rows[0]["customer_name"] != `'=HYPERLINK("x")` {
		t.Errorf("customer columns %v", rows[0])
	}
	// The accountant takes the same file with the numbers masked.
	books := csvExport(t, e, e.Staff(t, e.A, "books@a.test", auth.RoleAccountant), "2026-05-11", "2026-05-11")
	if len(books) != 1 || books[0]["customer_uuid"] != cust.UUID || books[0]["customer_phone"] != "******0002" {
		t.Errorf("accountant's export %v", books)
	}
	if got := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'transactions_exported' AND tenant_id = $1 AND detail->>'rows' = '2'`, e.A.ID); got != 1 {
		t.Errorf("export audit rows %d", got)
	}

	// The other shop sees nothing of it.
	if rows := csvExport(t, e, other, "2026-01-01", "2026-05-13"); len(rows) != 0 {
		t.Errorf("tenant B exported %v", rows)
	}
	b := e.Call(t, other, "GET", "/v1/admin/metrics", "", nil)
	if p := obj(b.Body, "year", "purchases"); n(p, "count") != 0 {
		t.Errorf("tenant B metrics %v", p)
	}

	for _, q := range []string{"", "from=2026-05-01", "from=x&to=2026-05-01", "from=2026-05-02&to=2026-05-01", "from=2025-01-01&to=2026-05-01"} {
		if r := e.Call(t, owner, "GET", "/v1/admin/transactions/export?"+q, "", nil); r.Status != 400 {
			t.Errorf("export %q: %d", q, r.Status)
		}
	}
}

func TestSIPMonitorAndDaySummary(t *testing.T) {
	e := New(t)
	e.Clock.Set(wednesday())
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	cust := e.Customer(t, e.A, "9876520003")
	other := e.Staff(t, e.B, "owner@b.test", auth.RoleOwner)

	plan := func(amount int64, body map[string]any) string {
		body["metal"], body["amount_paise"] = "gold", amount
		r := e.Call(t, cust, "POST", "/v1/sips", Key("sip"), body)
		if r.Status != 201 {
			t.Fatalf("sip: %d %v", r.Status, r.Body)
		}
		e.Clock.Advance(time.Second)
		return r.Str("uuid")
	}
	later := plan(1_000_00, map[string]any{"run_time": "15:00"})            // today and tomorrow
	plan(2_000_00, map[string]any{"run_time": "10:00"})                     // already past today: tomorrow
	plan(3_000_00, map[string]any{"frequency": "weekly", "day_of_week": 4}) // Thursday: tomorrow
	plan(4_000_00, map[string]any{"frequency": "weekly", "day_of_week": 1}) // Monday: neither
	paused := plan(5_000_00, map[string]any{"run_time": "15:00"})
	if r := e.Call(t, cust, "POST", "/v1/sips/"+paused+"/pause", "", nil); r.Status != 200 {
		t.Fatalf("pause: %d %v", r.Status, r.Body)
	}
	plan(700_00, map[string]any{"frequency": "weekly", "day_of_week": 3, "run_time": "15:00"}) // Wednesday: today only
	// A debit already planned and done this morning, and one planned ahead for tomorrow.
	done := plan(6_000_00, map[string]any{"frequency": "weekly", "day_of_week": 5})
	for when, outcome := range map[time.Time]string{
		time.Date(2026, 5, 13, 9, 0, 0, 0, istZone): "skipped_holiday",
		time.Date(2026, 5, 14, 9, 0, 0, 0, istZone): "scheduled",
	} {
		e.exec(t, `INSERT INTO sip_runs (tenant_id, sip_id, scheduled_for, outcome, amount_paise, payment_provider, created_at, updated_at)
			SELECT tenant_id, id, $2, $3, amount_paise, 'fake', now(), now() FROM sips WHERE uuid = $1::uuid`, done, when, outcome)
	}
	e.exec(t, `UPDATE sips SET failure_count = 2 WHERE uuid = $1::uuid`, later)

	sum := e.Call(t, owner, "GET", "/v1/admin/sips/summary", "", nil)
	today, tomorrow := obj(sum.Body, "today"), obj(sum.Body, "tomorrow")
	if today["date"] != "2026-05-13" || n(today, "count") != 3 || n(today, "amount_paise") != 7_700_00 {
		t.Errorf("today %v", today)
	}
	if tomorrow["date"] != "2026-05-14" || n(tomorrow, "count") != 4 || n(tomorrow, "amount_paise") != 12_000_00 {
		t.Errorf("tomorrow %v", tomorrow)
	}

	all := e.Call(t, owner, "GET", "/v1/admin/sips", "", nil)
	items := list(t, all, "items")
	if len(items) != 7 || items[0]["uuid"] != done || items[0]["last_outcome"] != "skipped_holiday" || items[0]["customer_phone"] != "9876520003" || all.Str("next_before") != "" {
		t.Fatalf("monitor %v", all.Body)
	}
	books := e.Call(t, e.Staff(t, e.A, "books@a.test", auth.RoleAccountant), "GET", "/v1/admin/sips", "", nil)
	if got := list(t, books, "items"); len(got) != 7 || got[0]["uuid"] != done || got[0]["customer_phone"] != "******0003" {
		t.Errorf("accountant's monitor %v", books.Body)
	}
	seen := map[any]bool{}
	before := ""
	for range 5 {
		r := e.Call(t, owner, "GET", "/v1/admin/sips?limit=2&before="+before, "", nil)
		for _, it := range list(t, r, "items") {
			seen[it["uuid"]] = true
		}
		if before = r.Str("next_before"); before == "" {
			break
		}
	}
	if len(seen) != 7 {
		t.Errorf("pages gave %d plans", len(seen))
	}
	for q, want := range map[string]int{"status=paused": 1, "status=active": 6, "failing=true": 1} {
		if got := list(t, e.Call(t, owner, "GET", "/v1/admin/sips?"+q, "", nil), "items"); len(got) != want {
			t.Errorf("%s: %d plans, want %d", q, len(got), want)
		}
	}
	for _, q := range []string{"status=gone", "limit=0", "limit=201", "before=x", "failing=yes", "before=00000000-0000-0000-0000-000000000000"} {
		if r := e.Call(t, owner, "GET", "/v1/admin/sips?"+q, "", nil); r.Status != 400 {
			t.Errorf("%s: %d", q, r.Status)
		}
	}

	if got := list(t, e.Call(t, owner, "GET", "/v1/admin/sips?failing=false", "", nil), "items"); len(got) != 7 {
		t.Errorf("failing=false: %d plans", len(got))
	}
	// Another shop's plan is not a cursor here.
	if r := e.Call(t, other, "GET", "/v1/admin/sips?before="+later, "", nil); r.Status != 400 {
		t.Errorf("tenant B cursor: %d %v", r.Status, r.Body)
	}
	if got := list(t, e.Call(t, other, "GET", "/v1/admin/sips", "", nil), "items"); len(got) != 0 {
		t.Errorf("tenant B sees %v", got)
	}
	b := e.Call(t, other, "GET", "/v1/admin/sips/summary", "", nil)
	if n(obj(b.Body, "today"), "count")+n(obj(b.Body, "tomorrow"), "count") != 0 {
		t.Errorf("tenant B summary %v", b.Body)
	}
}

func TestWithdrawalQueueHoldsWhatIsStillWaiting(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	cust := e.Customer(t, e.A, "9876520004")
	other := e.Staff(t, e.B, "owner@b.test", auth.RoleOwner)
	e.Fund(t, owner, cust, "gold", 2*RatePaiseG)
	ask := func() Resp {
		r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 100, "cash"))
		if r.Status != 201 {
			t.Fatalf("withdrawal: %d %v", r.Status, r.Body)
		}
		e.Clock.Advance(time.Minute)
		return r
	}
	first, second, third := ask(), ask(), ask()
	e.Call(t, owner, "POST", "/v1/withdrawals/"+second.Str("uuid")+"/accept", "", nil)
	e.Call(t, owner, "POST", "/v1/withdrawals/"+third.Str("uuid")+"/reject", "", nil)

	r := e.Call(t, owner, "GET", "/v1/admin/withdrawals", "", nil)
	q := list(t, r, "items")
	if len(q) != 2 || q[0]["uuid"] != first.Str("uuid") || q[1]["status"] != "accepted" || q[0]["customer_phone"] != "9876520004" ||
		r.Body["more"] != false || q[0]["on_hold"] != false {
		t.Fatalf("queue %v", r.Body)
	}
	for role, phone := range map[string]string{auth.RoleCounterStaff: "9876520004", auth.RoleAccountant: "******0004"} {
		got := e.Call(t, e.Staff(t, e.A, role+"@a.test", role), "GET", "/v1/admin/withdrawals", "", nil)
		if items := list(t, got, "items"); len(items) != 2 || items[0]["customer_phone"] != phone || items[1]["customer_phone"] != phone {
			t.Errorf("queue for %s: %v", role, got.Body)
		}
	}
	if _, leaked := q[0]["otp"]; leaked {
		t.Error("the queue shows a code")
	}
	if got := list(t, e.Call(t, other, "GET", "/v1/admin/withdrawals", "", nil), "items"); len(got) != 0 {
		t.Errorf("tenant B sees %v", got)
	}
	// The first request runs out before the second (30 minutes each).
	e.Clock.Advance(27*time.Minute + 30*time.Second)
	q = list(t, e.Call(t, owner, "GET", "/v1/admin/withdrawals", "", nil), "items")
	if len(q) != 1 || q[0]["uuid"] != second.Str("uuid") {
		t.Errorf("after expiry %v", q)
	}
}

func signIn(t *testing.T, e *Env, email, password string) Resp {
	t.Helper()
	return e.CallTenant(t, e.A, "", "POST", "/v1/auth/staff/login", "", map[string]any{"email": email, "password": password})
}

func TestStaffManagement(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	other := e.Staff(t, e.B, "owner@b.test", auth.RoleOwner)
	const pw, pw2 = "first-password-1", "second-password-2"

	add := e.Call(t, owner, "POST", "/v1/admin/staff", "", map[string]any{"email": "New@A.test", "role": "counter_staff", "password": pw})
	if add.Status != 201 || add.Str("email") != "new@a.test" || add.Str("role") != "counter_staff" || add.Body["active"] != true {
		t.Fatalf("add: %d %v", add.Status, add.Body)
	}
	id := add.Str("uuid")
	path := "/v1/admin/staff/" + id
	for name, c := range map[string]struct {
		body map[string]any
		code string
	}{
		"taken": {map[string]any{"email": "new@a.test", "role": "owner", "password": pw}, "email_taken"},
		"email": {map[string]any{"email": "nope", "role": "owner", "password": pw}, "invalid_email"},
		"role":  {map[string]any{"email": "x@a.test", "role": "god", "password": pw}, "invalid_role"},
		"weak":  {map[string]any{"email": "x@a.test", "role": "owner", "password": "short"}, "weak_password"},
		"empty": {map[string]any{"email": "x@a.test"}, "bad_request"},
	} {
		if r := e.Call(t, owner, "POST", "/v1/admin/staff", "", c.body); r.ErrCode() != c.code {
			t.Errorf("%s: %d %v", name, r.Status, r.Body)
		}
	}

	login := signIn(t, e, "new@a.test", pw)
	token := login.Str("access_token")
	if token == "" {
		t.Fatalf("sign in: %d %v", login.Status, login.Body)
	}
	me := func() int { return e.CallTenant(t, e.A, token, "GET", "/v1/auth/me", "", nil).Status }

	// The same value changes nothing: no sign out, no audit row.
	if r := e.Call(t, owner, "PATCH", path, "", map[string]any{"role": "counter_staff", "active": true}); r.Status != 200 || me() != 200 {
		t.Fatalf("no-op: %d %v", r.Status, r.Body)
	}
	if got := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'staff_changed'`); got != 0 {
		t.Errorf("no-op audited %d times", got)
	}

	// A new role signs the member out.
	if r := e.Call(t, owner, "PATCH", path, "", map[string]any{"role": "accountant"}); r.Status != 200 || r.Str("role") != "accountant" || me() != 401 {
		t.Fatalf("role: %d %v, me %d", r.Status, r.Body, me())
	}
	if r := e.Call(t, owner, "PATCH", path, "", map[string]any{"password": pw2}); r.Status != 200 {
		t.Fatalf("password: %d %v", r.Status, r.Body)
	}
	if signIn(t, e, "new@a.test", pw).Status != 401 {
		t.Error("the old password still signs in")
	}
	token = signIn(t, e, "new@a.test", pw2).Str("access_token")
	if me() != 200 {
		t.Fatal("the new password does not sign in")
	}
	if r := e.Call(t, owner, "PATCH", path, "", map[string]any{"active": false}); r.Status != 200 || me() != 401 {
		t.Fatalf("deactivate: %d %v", r.Status, r.Body)
	}
	if signIn(t, e, "new@a.test", pw2).Status != 401 {
		t.Error("a deactivated account signs in")
	}
	if got := e.Count(t, `SELECT count(*) FROM audit_logs a JOIN staff_users s ON s.id = a.entity_id
		WHERE a.entity = 'staff_user' AND a.action IN ('staff_created', 'staff_changed') AND s.uuid = $1::uuid AND a.actor_id = $2`,
		id, owner.Principal.StaffID); got != 4 {
		t.Errorf("audit rows %d, want 4", got)
	}
	if got := e.Count(t, `SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%password-%' OR detail::text LIKE '%argon%'`); got != 0 {
		t.Error("a password reached the audit log")
	}

	// Authenticator reset.
	reset := path + "/reset-totp"
	if r := e.Call(t, owner, "POST", reset, "", nil); r.ErrCode() != "not_enrolled" {
		t.Errorf("reset without one: %d %v", r.Status, r.Body)
	}
	e.exec(t, `INSERT INTO staff_totp (tenant_id, staff_id, key_id, wrapped_dek, ciphertext, confirmed_at)
		SELECT tenant_id, id, 'k', '\x00', '\x00', now() FROM staff_users WHERE uuid = $1::uuid`, id)
	staff := list(t, e.Call(t, owner, "GET", "/v1/admin/staff", "", nil), "items")
	if len(staff) != 2 || staff[1]["two_factor"] != true || staff[0]["two_factor"] != false {
		t.Fatalf("list %v", staff)
	}
	for k := range staff[1] {
		if strings.Contains(k, "password") {
			t.Errorf("list shows %s", k)
		}
	}
	// Another shop cannot see or touch the account.
	if got := list(t, e.Call(t, other, "GET", "/v1/admin/staff", "", nil), "items"); len(got) != 1 || got[0]["email"] != "owner@b.test" {
		t.Errorf("tenant B list %v", got)
	}
	for method, p := range map[string]string{"PATCH": path, "POST": reset} {
		if r := e.Call(t, other, method, p, "", map[string]any{"active": true}); r.Status != 404 {
			t.Errorf("tenant B %s: %d %v", method, r.Status, r.Body)
		}
	}
	if r := e.Call(t, owner, "POST", reset, "", nil); r.Status != 204 {
		t.Fatalf("reset: %d %v", r.Status, r.Body)
	}
	if got := e.Count(t, `SELECT count(*) FROM staff_totp`); got != 0 {
		t.Errorf("authenticators left %d", got)
	}

	// An owner cannot lock the shop out.
	self := "/v1/admin/staff/" + owner.UUID
	if r := e.Call(t, owner, "PATCH", self, "", map[string]any{"active": false}); r.ErrCode() != "cannot_change_self" {
		t.Errorf("self: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, owner, "POST", self+"/reset-totp", "", nil); r.ErrCode() != "cannot_change_self" {
		t.Errorf("self reset: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, owner, "PATCH", "/v1/admin/staff/nope", "", map[string]any{"active": false}); r.Status != 404 {
		t.Errorf("bad uuid: %d", r.Status)
	}
}

func TestTwoOwnersCannotDemoteEachOther(t *testing.T) {
	e := New(t)
	a := e.Staff(t, e.A, "one@a.test", auth.RoleOwner)
	b := e.Staff(t, e.A, "two@a.test", auth.RoleOwner)
	for round := range 5 {
		e.exec(t, `UPDATE staff_users SET role = 'owner' WHERE tenant_id = $1`, e.A.ID)
		role := auth.RoleAccountant
		var wg sync.WaitGroup
		errs := make([]error, 2)
		for i, c := range []struct{ by, on Session }{{a, b}, {b, a}} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				// The principal is from before the race, as for two requests already past sign in.
				_, errs[i] = e.Auth.ChangeStaff(e.Ctx(e.A), c.by.Principal, c.on.UUID, auth.MemberChange{Role: &role}, auth.Meta{IP: "10.0.0.3"})
			}()
		}
		wg.Wait()
		if got := e.Count(t, `SELECT count(*) FROM staff_users WHERE tenant_id = $1 AND role = 'owner' AND active`, e.A.ID); got != 1 {
			t.Fatalf("round %d: %d owners left (%v)", round, got, errs)
		}
	}
}

// countingRisk counts how the queue asks about holds.
type countingRisk struct {
	withdrawal.Risk
	one, many int
}

func (r *countingRisk) OnHold(ctx context.Context, tx pgx.Tx, id string) (bool, error) {
	r.one++
	return r.Risk.OnHold(ctx, tx, id)
}

func (r *countingRisk) HeldAmong(ctx context.Context, tx pgx.Tx, ids []string) (map[string]bool, error) {
	r.many++
	return r.Risk.HeldAmong(ctx, tx, ids)
}

func TestWithdrawalQueueMarksHeldRequestsInOneRead(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	cust := e.Customer(t, e.A, "9876520005")
	e.Fund(t, owner, cust, "gold", 2*RatePaiseG)
	var ids []string
	for range 4 {
		r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 100, "cash"))
		if r.Status != 201 {
			t.Fatalf("withdrawal: %d %v", r.Status, r.Body)
		}
		ids = append(ids, r.Str("uuid"))
		e.Clock.Advance(time.Second)
	}
	// The first is held, the second blocked, the third cleared by a review, the fourth never flagged.
	for i, hold := range []string{"held", "blocked", "none"} {
		e.exec(t, `INSERT INTO fraud_flags (tenant_id, rule, severity, reason_code, rule_version, settings_version, subject_uuid, dedup_key, hold)
			VALUES ($1, 'velocity', 'high', 'test', 1, 0, $2::uuid, $3, $4)`, e.A.ID, ids[i], "test-"+ids[i], hold)
	}
	risk := &countingRisk{Risk: e.Fraud}
	e.Withdrawal.Risk = risk

	q := list(t, e.Call(t, owner, "GET", "/v1/admin/withdrawals", "", nil), "items")
	if len(q) != 4 {
		t.Fatalf("queue %v", q)
	}
	for i, want := range []bool{true, true, false, false} {
		if q[i]["uuid"] != ids[i] || q[i]["on_hold"] != want {
			t.Errorf("request %d: %v, want on_hold %v", i, q[i], want)
		}
	}
	if risk.many != 1 || risk.one != 0 {
		t.Errorf("hold reads: %d batch and %d single, want 1 and 0", risk.many, risk.one)
	}
}
