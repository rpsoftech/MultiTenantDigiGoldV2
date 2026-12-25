package flowtest

import (
	"context"
	"encoding/base64"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

var uuidShape = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// sameEmailTenant adds n customers to tenant A that share one e-mail address, and returns them oldest first.
func sameEmailTenant(t *testing.T, e *Env, n int, phonePrefix string) []Session {
	t.Helper()
	var out []Session
	for i := 0; i < n; i++ {
		c := e.Customer(t, e.A, fmt.Sprintf("%s%02d", phonePrefix, i))
		seedIdentity(t, e, c.UUID, "shared@example.test", fmt.Sprintf("XXXXXX%03dA", i), fmt.Sprintf("%04d", 1000+i))
		out = append(out, c)
	}
	return out
}

// The paging cursor names the last flag of a page by time and public uuid. It never holds the internal numeric id.
func TestFlagCursorHoldsNoInternalId(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	sameEmailTenant(t, e, 4, "98765500") // 6 pairs, one flag each
	if res, err := e.Fraud.Scan(context.Background()); err != nil || res.Flags != 6 {
		t.Fatalf("scan: %+v %v", res, err)
	}
	all := flags(t, e, owner, "")
	if len(all) != 6 {
		t.Fatalf("flags: %d", len(all))
	}
	rows, err := e.DB.Admin.Query(context.Background(), `SELECT id::text FROM fraud_flags`)
	if err != nil {
		t.Fatal(err)
	}
	internal := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		internal[id] = true
	}
	rows.Close()

	var seen []string
	cursor := ""
	for page := 0; page < 10; page++ {
		q := "?limit=1"
		if cursor != "" {
			q += "&cursor=" + cursor
		}
		r := e.Call(t, owner, "GET", fraudPath+"/flags"+q, "", nil)
		if r.Status != 200 {
			t.Fatalf("page %d: %d %v", page, r.Status, r.Body)
		}
		items := r.Body["items"].([]any)
		if len(items) != 1 {
			t.Fatalf("page %d holds %d flags", page, len(items))
		}
		id := items[0].(map[string]any)["uuid"].(string)
		seen = append(seen, id)
		next, _ := r.Body["next_cursor"].(string)
		if next == "" {
			break
		}
		if _, err := strconv.ParseInt(next, 10, 64); err == nil || internal[next] {
			t.Fatalf("the cursor %q is an internal id", next)
		}
		raw, err := base64.RawURLEncoding.DecodeString(next)
		if err != nil {
			t.Fatalf("the cursor is not opaque text: %v", err)
		}
		_, last, ok := strings.Cut(string(raw), "|")
		if !ok || !uuidShape.MatchString(last) || last != id {
			t.Fatalf("the cursor must name the last flag of the page by its public uuid: %q (page ended with %s)", raw, id)
		}
		for part := range internal {
			if string(raw) == part {
				t.Fatalf("the cursor is an internal id")
			}
		}
		cursor = next
	}
	if len(seen) != 6 {
		t.Fatalf("paging saw %d flags, want 6: %v", len(seen), seen)
	}
	want := map[string]bool{}
	for _, f := range all {
		want[f["uuid"].(string)] = true
	}
	for _, id := range seen {
		if !want[id] {
			t.Fatalf("paging returned %s twice or from nowhere", id)
		}
		delete(want, id)
	}
	// A cursor that is not one of ours is refused, a number most of all.
	for _, bad := range []string{"1", "9223372036854775807", "not-a-cursor", base64.RawURLEncoding.EncodeToString([]byte("1|x"))} {
		if r := e.Call(t, owner, "GET", fraudPath+"/flags?cursor="+bad, "", nil); r.Status != 400 {
			t.Errorf("cursor %q: %d", bad, r.Status)
		}
	}
}

// The scan pages through every active customer and every pair; more than one batch of them is judged in full.
func TestScanLooksAtEveryCustomerBeyondOneBatch(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	e.Fraud.ScanBatch = 2
	staff := e.Staff(t, e.A, "s@a.test", "counter_staff")
	custs := sameEmailTenant(t, e, 4, "98765510") // 6 pairs, one flag each
	put := e.Call(t, owner, "PUT", fraudPath+"/settings", "", map[string]any{"settings": map[string]any{"velocity": map[string]any{
		"enabled": true, "window_minutes": 60, "max_transactions": 1, "max_daily_buy_paise": 50_000_000, "max_daily_withdrawal_requests": 3, "hold_withdrawals": true}},
		"note": "tight"})
	if put.Status != 200 {
		t.Fatalf("settings: %d %v", put.Status, put.Body)
	}
	for _, c := range custs { // two money movements each: over the limit of one
		e.Fund(t, staff, c, "gold", 60_000)
		e.Fund(t, staff, c, "gold", 60_000)
	}
	res, err := e.Fraud.Scan(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := e.Count(t, `SELECT count(*) FROM fraud_flags WHERE reason_code = 'velocity_txn_count'`); got != 4 {
		t.Fatalf("velocity flags: %d, want 4 (batch of 2, 4 active customers)", got)
	}
	if got := e.Count(t, `SELECT count(*) FROM fraud_flags WHERE reason_code = 'duplicate_shared_email'`); got != 6 {
		t.Fatalf("duplicate flags: %d, want 6 (batch of 2, 6 pairs)", got)
	}
	if res.Flags != 10 {
		t.Fatalf("scan result: %+v", res)
	}
	if again, _ := e.Fraud.Scan(context.Background()); again.Flags != 0 {
		t.Fatalf("a second scan raised %d", again.Flags)
	}
}

// An old pair is found when the older account verifies its KYC after the newer one joined.
func TestDuplicateScanSeesTheOlderAccountVerifyingLate(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	older := e.Customer(t, e.A, "9876552001")
	newer := e.Customer(t, e.A, "9876552002")
	seedIdentity(t, e, older.UUID, "o@example.test", "XXXXXX777A", "7777")
	seedIdentity(t, e, newer.UUID, "n@example.test", "XXXXXX777A", "7777")
	long := e.Clock.Now().Add(-1000 * time.Hour)
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE customers SET created_at = $1, kyc_verified_at = $1`, long); err != nil {
		t.Fatal(err)
	}
	if res, err := e.Fraud.Scan(context.Background()); err != nil || res.Flags != 0 {
		t.Fatalf("an old pair was flagged: %+v %v", res, err)
	}
	// Only the older one verifies now.
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE customers SET kyc_verified_at = $2 WHERE uuid = $1::uuid`, older.UUID, e.Clock.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	res, err := e.Fraud.Scan(context.Background())
	if err != nil || res.Flags != 1 {
		t.Fatalf("scan: %+v %v", res, err)
	}
	f := flagByReason(t, flags(t, e, owner, "?rule=duplicate_account"), "duplicate_kyc")
	if f["customer_uuid"] != newer.UUID {
		t.Fatalf("the flag is about the newer account: %v", f)
	}
}

// Several people resolving one flag at once: one wins, the rest are told it is resolved, and there is one decision.
func TestConcurrentResolveHasOneWinner(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	sameEmailTenant(t, e, 2, "98765530")
	if res, err := e.Fraud.Scan(context.Background()); err != nil || res.Flags != 1 {
		t.Fatalf("scan: %+v %v", res, err)
	}
	id := flags(t, e, owner, "")[0]["uuid"].(string)
	// The update of a flag takes a moment inside its transaction, so everyone who read the flag as open before the
	// first one commits really is in flight together.
	if _, err := e.DB.Admin.Exec(context.Background(), `
CREATE FUNCTION slow_flag_update() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_sleep(0.3); RETURN NEW; END $$;
CREATE TRIGGER slow_flag_update BEFORE UPDATE ON fraud_flags FOR EACH ROW EXECUTE FUNCTION slow_flag_update();`); err != nil {
		t.Fatal(err)
	}
	const n = 8
	codes := make([]int, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			r, err := e.TryCall(owner, "POST", fraudPath+"/flags/"+id+"/resolve", "", map[string]any{"resolution": "dismissed", "note": fmt.Sprintf("person %d", i)})
			errs[i], codes[i] = err, r.Status
			if err == nil && r.Status == 409 && r.ErrCode() != "already_resolved" {
				errs[i] = fmt.Errorf("409 with code %q", r.ErrCode())
			}
		}(i)
	}
	close(start)
	wg.Wait()
	won, lost := 0, 0
	for i := range codes {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		switch codes[i] {
		case 200:
			won++
		case 409:
			lost++
		default:
			t.Fatalf("status %d", codes[i])
		}
	}
	if won != 1 || lost != n-1 {
		t.Fatalf("%d winners and %d losers: %v", won, lost, codes)
	}
	if got := e.Count(t, `SELECT count(*) FROM fraud_decisions WHERE decision = 'dismissed'`); got != 1 {
		t.Fatalf("dismiss decisions: %d", got)
	}
	if got := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'fraud_flag.dismissed'`); got != 1 {
		t.Fatalf("resolve audit rows: %d", got)
	}
	if got := e.Count(t, `SELECT count(*) FROM events WHERE event_type = 'fraud.flag.resolved'`); got != 1 {
		t.Fatalf("resolved events: %d", got)
	}
}

// Saves of the limits queue up: every one gets its own version, with no gap and no repeat.
func TestConcurrentSettingsSavesGetOwnVersions(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	const n = 6
	versions := make([]int, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			r, err := e.TryCall(owner, "PUT", fraudPath+"/settings", "", map[string]any{"settings": map[string]any{"velocity": map[string]any{
				"enabled": true, "window_minutes": 60, "max_transactions": 5 + i, "max_daily_buy_paise": 50_000_000, "max_daily_withdrawal_requests": 3, "hold_withdrawals": true}},
				"note": fmt.Sprintf("save %d", i)})
			if err == nil && r.Status != 200 {
				err = fmt.Errorf("status %d %v", r.Status, r.Body)
			}
			errs[i] = err
			if err == nil {
				versions[i] = int(r.Int("version"))
			}
		}(i)
	}
	close(start)
	wg.Wait()
	seen := map[int]bool{}
	for i := range versions {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		if versions[i] < 1 || versions[i] > n || seen[versions[i]] {
			t.Fatalf("versions %v", versions)
		}
		seen[versions[i]] = true
	}
	if got := e.Count(t, `SELECT count(*) FROM fraud_settings`); got != n {
		t.Fatalf("stored versions: %d", got)
	}
	if got := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'fraud_settings.save'`); got != n {
		t.Fatalf("save audit rows: %d", got)
	}
}

// Scans running at the same time raise each flag once.
func TestConcurrentScansRaiseEachFlagOnce(t *testing.T) {
	e := New(t)
	sameEmailTenant(t, e, 4, "98765540") // 6 pairs, 6 flags
	// Each new flag takes a moment to write, so the scans really overlap on the same findings.
	if _, err := e.DB.Admin.Exec(context.Background(), `
CREATE FUNCTION slow_flag_insert() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_sleep(0.05); RETURN NEW; END $$;
CREATE TRIGGER slow_flag_insert BEFORE INSERT ON fraud_flags FOR EACH ROW EXECUTE FUNCTION slow_flag_insert();`); err != nil {
		t.Fatal(err)
	}
	const n = 6
	results := make([]int, n)
	tenants := make([]int, n)
	errs := make([]error, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			res, err := e.Fraud.Scan(context.Background())
			results[i], tenants[i], errs[i] = res.Flags, res.Tenants, err
		}(i)
	}
	close(start)
	wg.Wait()
	total := 0
	for i := range results {
		if errs[i] != nil {
			t.Fatal(errs[i])
		}
		// A tenant whose scan failed is skipped and not counted: every scan must get through both tenants.
		if tenants[i] != 2 {
			t.Fatalf("scan %d finished %d tenants, want 2", i, tenants[i])
		}
		total += results[i]
	}
	if total != 6 {
		t.Fatalf("scans reported %d new flags between them (%v), want 6", total, results)
	}
	for _, q := range []string{`SELECT count(*) FROM fraud_flags`, `SELECT count(*) FROM fraud_decisions`, `SELECT count(*) FROM events WHERE event_type = 'fraud.flag.raised'`} {
		if got := e.Count(t, q); got != 6 {
			t.Fatalf("%s = %d, want 6", q, got)
		}
	}
}

// A gold and a silver request made at the same moment are judged one after the other: the count of requests of the
// day covers both, so exactly one of them is the one over the limit. The ledger is not touched by either.
func TestConcurrentGoldAndSilverRequestsShareOneDailyCount(t *testing.T) {
	e, staff, owner, cust := fraudWorld(t, "9876560001")
	e.Fund(t, staff, cust, "silver", 600_000)
	for i := 0; i < 2; i++ { // two requests so far; the limit is three a day
		if r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 100, "cash")); r.Status != 201 {
			t.Fatalf("request %d: %d %v", i+1, r.Status, r.Body)
		}
	}
	rows := ledgerRows(e, t)
	// Each insert of a request waits, inside its transaction, until the other request has inserted too (or a moment
	// has passed). So the two are really in flight together: without a lock per customer both would count three
	// requests and neither would be flagged.
	if _, err := e.DB.Admin.Exec(context.Background(), `
CREATE SEQUENCE request_barrier MINVALUE 0 START 0;
CREATE FUNCTION wait_for_other_request() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE give_up timestamptz := clock_timestamp() + interval '1 second';
BEGIN
  PERFORM nextval('request_barrier');
  WHILE (SELECT last_value FROM request_barrier) < 1 AND clock_timestamp() < give_up LOOP PERFORM pg_sleep(0.001); END LOOP;
  RETURN NULL;
END $$;
CREATE TRIGGER wait_for_other_request AFTER INSERT ON withdrawal_requests FOR EACH ROW EXECUTE FUNCTION wait_for_other_request();`); err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	var wg sync.WaitGroup
	statuses := make([]int, 2)
	errs := make([]error, 2)
	for i, metal := range []string{"gold", "silver"} {
		wg.Add(1)
		go func(i int, metal string) {
			defer wg.Done()
			<-start
			r, err := e.TryCall(cust, "POST", "/v1/withdrawals", Key("w"), wd(metal, 100, "cash"))
			statuses[i], errs[i] = r.Status, err
		}(i, metal)
	}
	close(start)
	wg.Wait()
	for i := range statuses {
		if errs[i] != nil || statuses[i] != 201 {
			t.Fatalf("request %d: %d %v", i, statuses[i], errs[i])
		}
	}
	fl := flags(t, e, owner, "?rule=velocity")
	if len(fl) != 1 || fl[0]["reason_code"] != "velocity_withdrawal_requests" {
		t.Fatalf("exactly one of the two is over the limit: %v", fl)
	}
	if n := fl[0]["inputs"].(map[string]any)["requests_today"].(float64); n != 4 {
		t.Fatalf("the later request must see all four: %v", fl[0]["inputs"])
	}
	if got := ledgerRows(e, t); got != rows {
		t.Fatalf("requests wrote %d ledger rows", got-rows)
	}
}
