package flowtest

import (
	"net/http"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
)

func list(t *testing.T, r Resp, key string) []map[string]any {
	t.Helper()
	raw, ok := r.Body[key].([]any)
	if !ok {
		t.Fatalf("no %s list: %d %v", key, r.Status, r.Body)
	}
	out := make([]map[string]any, len(raw))
	for i, v := range raw {
		out[i] = v.(map[string]any)
	}
	return out
}

func TestWalletBalanceAndPassbookComeFromTheLedger(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "counter@a.test", auth.RoleCounterStaff)
	cust := e.Customer(t, e.A, "9876500001")

	empty := e.Call(t, cust, "GET", "/v1/wallet/balance", "", nil)
	if empty.Status != 200 || empty.Int("gold_mg") != 0 || empty.Int("silver_mg") != 0 {
		t.Fatalf("empty balance: %d %v", empty.Status, empty.Body)
	}
	if r := e.Call(t, cust, "GET", "/v1/wallet/passbook", "", nil); r.Status != 200 || len(list(t, r, "entries")) != 0 {
		t.Fatalf("empty passbook: %d %v", r.Status, r.Body)
	}

	gold := e.Fund(t, staff, cust, "gold", RatePaiseG)
	e.Clock.Advance(time.Minute)
	silver := e.Fund(t, staff, cust, "silver", 2*RatePaiseG)
	e.Clock.Advance(time.Minute)
	more := e.Fund(t, staff, cust, "gold", RatePaiseG)

	b := e.Call(t, cust, "GET", "/v1/wallet/balance", "", nil)
	if b.Int("gold_mg") != gold+more || b.Int("silver_mg") != silver || b.Int("gold_mg") != e.BalanceMg(t, cust.UUID, "gold") {
		t.Fatalf("balance %v, want gold %d silver %d", b.Body, gold+more, silver)
	}
	if got := b.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control %q", got)
	}

	// Pages of one walk every entry once, newest first.
	var metals []string
	var total int64
	before := ""
	for range 5 {
		r := e.Call(t, cust, "GET", "/v1/wallet/passbook?limit=1&before="+before, "", nil)
		page := list(t, r, "entries")
		if len(page) != 1 {
			t.Fatalf("page: %d %v", r.Status, r.Body)
		}
		metals = append(metals, page[0]["metal"].(string))
		total += int64(page[0]["quantity_mg"].(float64))
		if page[0]["kind"] != "buy_counter" || page[0]["amount_paise"].(float64) <= 0 {
			t.Errorf("entry %v", page[0])
		}
		if before = r.Str("next_before"); before == "" {
			break
		}
	}
	if len(metals) != 3 || metals[0] != "gold" || metals[1] != "silver" || metals[2] != "gold" || total != gold+silver+more {
		t.Fatalf("walked %v, total %d", metals, total)
	}

	for _, q := range []string{"limit=0", "limit=201", "limit=x", "before=nope"} {
		if r := e.Call(t, cust, "GET", "/v1/wallet/passbook?"+q, "", nil); r.Status != http.StatusBadRequest {
			t.Errorf("%s: %d %v", q, r.Status, r.Body)
		}
	}
}

// The uuid a passbook entry carries is what POST /v1/invoices takes; only a purchase entry has one.
func TestPassbookNamesThePurchaseBehindAnEntry(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	cust := w.customer(t, e.A, "9876500001")
	txn := w.buy(t, cust, 103_000)

	entry := list(t, e.Call(t, cust, "GET", "/v1/wallet/passbook", "", nil), "entries")[0]
	if entry["transaction_uuid"] != txn || entry["uuid"] == txn {
		t.Fatalf("purchase entry %v, want transaction %s", entry, txn)
	}
	if r := w.issue(t, cust, entry["transaction_uuid"].(string)); r.Status != 201 || r.Str("transaction_uuid") != txn {
		t.Fatalf("invoice from the entry: %d %v", r.Status, r.Body)
	}

	// The correction is not a purchase. The entry it corrects still is, so its invoice can still be opened.
	e.Clock.Advance(time.Minute)
	w.reverse(t, e.A, txn)
	entries := list(t, e.Call(t, cust, "GET", "/v1/wallet/passbook", "", nil), "entries")
	if len(entries) != 2 || entries[0]["kind"] != "reversal" || entries[1]["transaction_uuid"] != txn {
		t.Fatalf("after the reversal %v", entries)
	}
	if _, ok := entries[0]["transaction_uuid"]; ok {
		t.Fatalf("a reversal names a purchase: %v", entries[0])
	}
}

func TestWalletIsOnlyTheSignedInCustomersOwn(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "counter@a.test", auth.RoleCounterStaff)
	rich := e.Customer(t, e.A, "9876500001")
	other := e.Customer(t, e.A, "9876500002")
	elsewhere := e.Customer(t, e.B, "9876500001")
	e.Fund(t, staff, rich, "gold", RatePaiseG)
	entry := list(t, e.Call(t, rich, "GET", "/v1/wallet/passbook", "", nil), "entries")[0]["uuid"].(string)

	for name, s := range map[string]Session{"another customer": other, "same phone at another shop": elsewhere} {
		if b := e.Call(t, s, "GET", "/v1/wallet/balance", "", nil); b.Status != 200 || b.Int("gold_mg") != 0 {
			t.Errorf("%s sees a balance: %d %v", name, b.Status, b.Body)
		}
		for _, path := range []string{"/v1/wallet/passbook", "/v1/wallet/passbook?before=" + entry} {
			if r := e.Call(t, s, "GET", path, "", nil); r.Status != 200 || len(list(t, r, "entries")) != 0 {
				t.Errorf("%s reads %s: %d %v", name, path, r.Status, r.Body)
			}
		}
	}
	for _, path := range []string{"/v1/wallet/balance", "/v1/wallet/passbook", "/v1/sips"} {
		if r := e.CallTenant(t, e.B, rich.Token, "GET", path, "", nil); r.Status != http.StatusUnauthorized {
			t.Errorf("token of another tenant on %s: %d", path, r.Status)
		}
		if r := e.CallTenant(t, e.A, "", "GET", path, "", nil); r.Status != http.StatusUnauthorized {
			t.Errorf("nobody on %s: %d", path, r.Status)
		}
		if r := e.Call(t, staff, "GET", path, "", nil); r.Status != http.StatusForbidden {
			t.Errorf("staff on %s: %d", path, r.Status)
		}
	}
}

func TestCustomerSIPLifecycleAndIdempotency(t *testing.T) {
	e := New(t)
	cust := e.Customer(t, e.A, "9876500001")
	body := map[string]any{"metal": "gold", "amount_paise": 50_000}

	if r := e.Call(t, cust, "POST", "/v1/sips", "", body); r.Status != 400 || r.ErrCode() != "idempotency_key_required" {
		t.Fatalf("no key: %d %v", r.Status, r.Body)
	}
	key := Key("sip")
	first := e.Call(t, cust, "POST", "/v1/sips", key, body)
	if first.Status != 201 || first.Str("status") != "active" || first.Str("frequency") != "daily" || first.Str("run_time") != "10:00" || first.Str("next_run_at") == "" {
		t.Fatalf("create: %d %v", first.Status, first.Body)
	}
	again := e.Call(t, cust, "POST", "/v1/sips", key, body)
	if again.Status != 200 || again.Str("uuid") != first.Str("uuid") {
		t.Fatalf("replay: %d %v", again.Status, again.Body)
	}
	if r := e.Call(t, cust, "POST", "/v1/sips", key, map[string]any{"metal": "gold", "amount_paise": 60_000}); r.Status != 409 || r.ErrCode() != "idempotency_key_reused" {
		t.Fatalf("key reused: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM sips`); n != 1 {
		t.Fatalf("%d plans", n)
	}

	path := "/v1/sips/" + first.Str("uuid")
	if r := e.Call(t, cust, "GET", path, "", nil); r.Status != 200 || r.Str("uuid") != first.Str("uuid") {
		t.Fatalf("read: %d %v", r.Status, r.Body)
	}
	for _, step := range []struct{ do, want string }{
		{"pause", "paused"}, {"pause", "paused"}, {"resume", "active"}, {"resume", "active"}, {"cancel", "cancelled"}, {"cancel", "cancelled"},
	} {
		r := e.Call(t, cust, "POST", path+"/"+step.do, "", nil)
		if r.Status != 200 || r.Str("status") != step.want || (r.Str("next_run_at") != "") != (step.want == "active") {
			t.Fatalf("%s: %d %v", step.do, r.Status, r.Body)
		}
	}
	if r := e.Call(t, cust, "POST", path+"/resume", "", nil); r.Status != 409 || r.ErrCode() != "bad_state" {
		t.Fatalf("resume cancelled: %d %v", r.Status, r.Body)
	}
	// Repeats change nothing, so each real change left one audit row.
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action IN ('sip_created','sip_paused','sip_resumed','sip_cancelled')`); n != 4 {
		t.Fatalf("%d audit rows", n)
	}
	if got := list(t, e.Call(t, cust, "GET", "/v1/sips", "", nil), "sips"); len(got) != 1 || got[0]["status"] != "cancelled" {
		t.Fatalf("list: %v", got)
	}

	weekly := e.Call(t, cust, "POST", "/v1/sips", Key("sip"), map[string]any{"metal": "silver", "amount_paise": 50_000, "frequency": "weekly", "day_of_week": 3, "run_time": "15:30"})
	if weekly.Status != 201 || weekly.Int("day_of_week") != 3 || weekly.Str("run_time") != "15:30" {
		t.Fatalf("weekly: %d %v", weekly.Status, weekly.Body)
	}
	for _, bad := range []map[string]any{
		{"metal": "tin", "amount_paise": 100}, {"metal": "gold", "amount_paise": 0},
		{"metal": "gold", "amount_paise": 100, "frequency": "weekly"}, {"metal": "gold", "amount_paise": 100, "run_time": "25:00"},
	} {
		if r := e.Call(t, cust, "POST", "/v1/sips", Key("sip"), bad); r.Status != 400 {
			t.Errorf("%v: %d %v", bad, r.Status, r.Body)
		}
	}
}

func TestSIPIsOnlyTheSignedInCustomersOwn(t *testing.T) {
	e := New(t)
	owner := e.Customer(t, e.A, "9876500001")
	other := e.Customer(t, e.A, "9876500002")
	elsewhere := e.Customer(t, e.B, "9876500001")
	body := map[string]any{"metal": "gold", "amount_paise": 50_000}
	key := Key("sip")
	made := e.Call(t, owner, "POST", "/v1/sips", key, body)
	if made.Status != 201 {
		t.Fatalf("create: %d %v", made.Status, made.Body)
	}
	path := "/v1/sips/" + made.Str("uuid")

	for name, s := range map[string]Session{"another customer": other, "customer of another shop": elsewhere} {
		if r := e.Call(t, s, "GET", path, "", nil); r.Status != 404 {
			t.Errorf("%s reads: %d %v", name, r.Status, r.Body)
		}
		for _, do := range []string{"pause", "resume", "cancel"} {
			if r := e.Call(t, s, "POST", path+"/"+do, "", nil); r.Status != 404 {
				t.Errorf("%s %s: %d %v", name, do, r.Status, r.Body)
			}
		}
		if r := e.Call(t, s, "GET", "/v1/sips", "", nil); len(list(t, r, "sips")) != 0 {
			t.Errorf("%s lists: %v", name, r.Body)
		}
	}
	// Someone else's key never hands over their plan.
	if r := e.Call(t, other, "POST", "/v1/sips", key, body); r.Status != 409 {
		t.Errorf("another customer reuses the key: %d %v", r.Status, r.Body)
	}
	// Keys are per shop: the same one makes a separate plan at shop B.
	if r := e.Call(t, elsewhere, "POST", "/v1/sips", key, body); r.Status != 201 || r.Str("uuid") == made.Str("uuid") {
		t.Errorf("same key at another shop: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, owner, "GET", path, "", nil); r.Str("status") != "active" {
		t.Errorf("plan was changed: %v", r.Body)
	}
}
