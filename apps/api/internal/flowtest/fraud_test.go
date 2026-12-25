package flowtest

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/webhooks"
)

const fraudPath = "/v1/admin/fraud"

// fraudWorld is a funded tenant A with the fraud check attached to withdrawals, a counter staff and an owner.
// The customer holds 10 g of gold, all of it bought a moment ago.
func fraudWorld(t *testing.T, phone string) (*Env, Session, Session, Session) {
	t.Helper()
	e, staff, cust := fundedWorld(t, phone)
	e.Withdrawal.Risk = e.Fraud
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	return e, staff, owner, cust
}

func flags(t *testing.T, e *Env, owner Session, query string) []map[string]any {
	t.Helper()
	r := e.Call(t, owner, "GET", fraudPath+"/flags"+query, "", nil)
	if r.Status != 200 {
		t.Fatalf("list flags: %d %v", r.Status, r.Body)
	}
	items, _ := r.Body["items"].([]any)
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		out = append(out, it.(map[string]any))
	}
	return out
}

func flagByReason(t *testing.T, fs []map[string]any, reason string) map[string]any {
	t.Helper()
	for _, f := range fs {
		if f["reason_code"] == reason {
			return f
		}
	}
	t.Fatalf("no flag with reason %q in %v", reason, fs)
	return nil
}

func ledgerRows(e *Env, t *testing.T) int { return e.Count(t, `SELECT count(*) FROM ledger_entries`) }

// A request for most of what was just bought is held. The hold stops accept and complete, leaves the ledger and the
// wallet alone, and does not count the wrong code. A person lifts it; then the request goes through.
func TestUnusualWithdrawalIsHeldAndTheLedgerStaysUntouched(t *testing.T) {
	e, staff, owner, cust := fraudWorld(t, "9876530001")
	rows, bal := ledgerRows(e, t), e.BalanceMg(t, cust.UUID, "gold")

	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 9000, "cash")) // 90 percent of what was bought
	if cr.Status != 201 || cr.Str("status") != "requested" {
		t.Fatalf("a flagged request is still made: %d %v", cr.Status, cr.Body)
	}
	fl := flags(t, e, owner, "")
	if len(fl) != 1 {
		t.Fatalf("flags: %v", fl)
	}
	f := fl[0]
	if f["rule"] != "unusual_withdrawal" || f["reason_code"] != "withdrawal_recent_buy" || f["hold"] != "held" || f["status"] != "open" ||
		f["withdrawal_uuid"] != cr.Str("uuid") || f["customer_uuid"] != cust.UUID || f["severity"] != "medium" {
		t.Fatalf("flag: %v", f)
	}
	base := "/v1/withdrawals/" + cr.Str("uuid")
	before := e.plantCode(t, e.A, cr.Str("uuid")) // a held request is handed none

	if ac := e.Call(t, staff, "POST", base+"/accept", "", nil); ac.Status != 409 || ac.ErrCode() != "on_hold" {
		t.Fatalf("accept while held: %d %v", ac.Status, ac.Body)
	}
	co := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": "000000"})
	if co.Status != 409 || co.ErrCode() != "on_hold" {
		t.Fatalf("complete while held: %d %v", co.Status, co.Body)
	}
	if n := e.Count(t, `SELECT otp_attempts FROM withdrawal_requests WHERE uuid = $1::uuid`, cr.Str("uuid")); n != 0 {
		t.Fatalf("a held request counted a wrong code: %d", n)
	}
	if ledgerRows(e, t) != rows || e.BalanceMg(t, cust.UUID, "gold") != bal {
		t.Fatal("a hold touched the ledger")
	}

	// Dismissing the flag releases it.
	rs := e.Call(t, owner, "POST", fraudPath+"/flags/"+f["uuid"].(string)+"/resolve", "", map[string]any{"resolution": "dismissed", "note": "customer is buying a gift, checked by phone"})
	if rs.Status != 200 || rs.Str("status") != "dismissed" || rs.Str("hold") != "released" {
		t.Fatalf("dismiss: %d %v", rs.Status, rs.Body)
	}
	if ac := e.Call(t, staff, "POST", base+"/accept", "", nil); ac.Status != 200 {
		t.Fatalf("accept after release: %d %v", ac.Status, ac.Body)
	}
	e.Clock.Advance(time.Minute)
	// The release issued a new code: the one from before the review no longer works.
	code, ok := e.Notify.LastCode()
	if !ok || code.Purpose != notify.PurposeWithdrawal {
		t.Fatal("no new code after release")
	}
	if co := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": before}); co.Status != 422 || co.ErrCode() != "invalid_otp" {
		t.Fatalf("old code after release: %d %v", co.Status, co.Body)
	}
	if co := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": code.OTP}); co.Status != 200 || co.Str("status") != "completed" {
		t.Fatalf("complete after release: %d %v", co.Status, co.Body)
	}
	if ledgerRows(e, t) != rows+1 || e.BalanceMg(t, cust.UUID, "gold") != bal-9000 {
		t.Fatal("the released request must debit exactly once")
	}
}

// Confirming a flag blocks the request: it can only be rejected. Still nothing reaches the ledger.
func TestConfirmedFlagBlocksTheRequestAndItCanBeRejected(t *testing.T) {
	e, staff, owner, cust := fraudWorld(t, "9876530002")
	rows := ledgerRows(e, t)
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 9500, "cash"))
	f := flagByReason(t, flags(t, e, owner, ""), "withdrawal_recent_buy")
	rs := e.Call(t, owner, "POST", fraudPath+"/flags/"+f["uuid"].(string)+"/resolve", "", map[string]any{"resolution": "confirmed", "note": "same person cashes out every week"})
	if rs.Status != 200 || rs.Str("status") != "confirmed" || rs.Str("hold") != "blocked" {
		t.Fatalf("confirm: %d %v", rs.Status, rs.Body)
	}
	base := "/v1/withdrawals/" + cr.Str("uuid")
	code := e.plantCode(t, e.A, cr.Str("uuid")) // a held request is handed none
	for _, step := range []string{"/accept"} {
		if r := e.Call(t, staff, "POST", base+step, "", nil); r.Status != 409 || r.ErrCode() != "on_hold" {
			t.Fatalf("%s while blocked: %d %v", step, r.Status, r.Body)
		}
	}
	if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": code}); r.Status != 409 || r.ErrCode() != "on_hold" {
		t.Fatalf("complete with the right code while blocked: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, staff, "POST", base+"/reject", "", map[string]any{"reason": "fraud review"}); r.Status != 200 || r.Str("status") != "rejected" {
		t.Fatalf("reject: %d %v", r.Status, r.Body)
	}
	if ledgerRows(e, t) != rows {
		t.Fatal("a blocked request touched the ledger")
	}
}

func TestVelocityOfWithdrawalRequestsHoldsOnlyTheRequestOverTheLimit(t *testing.T) {
	e, _, owner, cust := fraudWorld(t, "9876530003")
	var uuids []string
	for i := 0; i < 4; i++ {
		cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 500, "cash")) // 5 percent each: no other rule
		if cr.Status != 201 {
			t.Fatalf("request %d: %d %v", i+1, cr.Status, cr.Body)
		}
		uuids = append(uuids, cr.Str("uuid"))
	}
	fl := flags(t, e, owner, "?rule=velocity")
	if len(fl) != 1 {
		t.Fatalf("flags: %v", fl)
	}
	f := fl[0]
	if f["reason_code"] != "velocity_withdrawal_requests" || f["withdrawal_uuid"] != uuids[3] || f["hold"] != "held" || f["severity"] != "high" {
		t.Fatalf("the fourth request must carry the flag: %v", f)
	}
	inputs := f["inputs"].(map[string]any)
	if inputs["requests_today"].(float64) != 4 || inputs["limit"].(float64) != 3 {
		t.Fatalf("inputs: %v", inputs)
	}
	if n := e.Count(t, `SELECT count(*) FROM fraud_flags WHERE hold = 'held'`); n != 1 {
		t.Fatalf("held flags: %d", n)
	}
}

// Asking again with the same Idempotency-Key runs no check and raises nothing; running the scan twice raises once.
func TestFlagsAreRaisedOnceWhenWorkIsReplayed(t *testing.T) {
	e, _, owner, cust := fraudWorld(t, "9876530004")
	key := Key("w")
	first := e.Call(t, cust, "POST", "/v1/withdrawals", key, wd("gold", 9000, "cash"))
	again := e.Call(t, cust, "POST", "/v1/withdrawals", key, wd("gold", 9000, "cash"))
	if first.Status != 201 || again.Status != 200 || first.Str("uuid") != again.Str("uuid") {
		t.Fatalf("replay: %d %d", first.Status, again.Status)
	}
	if n := len(flags(t, e, owner, "")); n != 1 {
		t.Fatalf("flags after replay: %d", n)
	}
	flagEvents := e.Count(t, `SELECT count(*) FROM events WHERE event_type = 'fraud.flag.raised'`)
	decisions := e.Count(t, `SELECT count(*) FROM fraud_decisions`)

	// The same finding saved again (a handler that ran twice) adds nothing.
	put := e.Call(t, owner, "PUT", fraudPath+"/settings", "", map[string]any{"settings": map[string]any{"velocity": map[string]any{
		"enabled": true, "window_minutes": 60, "max_transactions": 1, "max_daily_buy_paise": 50_000_000, "max_daily_withdrawal_requests": 3, "hold_withdrawals": true}},
		"note": "tight"})
	if put.Status != 200 || put.Int("version") != 1 {
		t.Fatalf("settings: %d %v", put.Status, put.Body)
	}
	e.Fund(t, e.Staff(t, e.A, "s2@a.test", "counter_staff"), cust, "gold", 600_000)
	e.Fund(t, e.Staff(t, e.A, "s3@a.test", "counter_staff"), cust, "gold", 600_000)
	r1, err := e.Fraud.Scan(context.Background())
	if err != nil || r1.Flags == 0 {
		t.Fatalf("scan: %+v %v", r1, err)
	}
	r2, err := e.Fraud.Scan(context.Background())
	if err != nil || r2.Flags != 0 {
		t.Fatalf("a second scan over the same facts raised %d flags (%v)", r2.Flags, err)
	}
	if n := e.Count(t, `SELECT count(*) FROM fraud_flags WHERE reason_code = 'velocity_txn_count'`); n != 1 {
		t.Fatalf("velocity flags: %d", n)
	}
	if e.Count(t, `SELECT count(*) FROM events WHERE event_type = 'fraud.flag.raised'`) != flagEvents+1 {
		t.Fatal("each flag publishes one event")
	}
	if e.Count(t, `SELECT count(*) FROM fraud_decisions`) != decisions+1 {
		t.Fatal("each flag records one decision")
	}
	fl := flags(t, e, owner, "?rule=velocity")
	if fl[0]["settings_version"].(float64) != 1 {
		t.Fatalf("the flag must say which limits raised it: %v", fl[0])
	}
}

func seedIdentity(t *testing.T, e *Env, customerUUID, email, pan, aadhaar string) {
	t.Helper()
	if _, err := e.DB.Admin.Exec(context.Background(),
		`UPDATE customers SET email = $2, kyc_pan_masked = $3, kyc_aadhaar_last4 = $4 WHERE uuid = $1::uuid`, customerUUID, email, pan, aadhaar); err != nil {
		t.Fatal(err)
	}
}

// Customer accounts are separate per tenant: the same phone, e-mail and KYC in two shops is two people, never a duplicate.
// Inside one shop it is flagged, and only that shop sees it.
func TestDuplicateAccountsAreFlaggedInsideATenantNeverAcross(t *testing.T) {
	e := New(t)
	ownerA := e.Staff(t, e.A, "owner@a.test", "owner")
	ownerB := e.Staff(t, e.B, "owner@b.test", "owner")
	a1 := e.Customer(t, e.A, "9876540001")
	b1 := e.Customer(t, e.B, "9876540001") // the same phone in the other shop
	seedIdentity(t, e, a1.UUID, "same@example.test", "XXXXXX123A", "4321")
	seedIdentity(t, e, b1.UUID, "same@example.test", "XXXXXX123A", "4321")

	res, err := e.Fraud.Scan(context.Background())
	if err != nil || res.Flags != 0 {
		t.Fatalf("the same person in two shops was flagged: %+v %v", res, err)
	}
	if n := e.Count(t, `SELECT count(*) FROM fraud_flags`); n != 0 {
		t.Fatalf("flags: %d", n)
	}

	// A second account in shop A with the same e-mail and KYC, and a WhatsApp number that is the first one's phone.
	a2 := e.Customer(t, e.A, "9876540002")
	seedIdentity(t, e, a2.UUID, "SAME@example.test", "XXXXXX123A", "4321")
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE customers SET whatsapp = '9876540001' WHERE uuid = $1::uuid`, a2.UUID); err != nil {
		t.Fatal(err)
	}
	res, err = e.Fraud.Scan(context.Background())
	if err != nil || res.Flags != 3 {
		t.Fatalf("scan: %+v %v", res, err)
	}
	fl := flags(t, e, ownerA, "?rule=duplicate_account")
	if len(fl) != 3 {
		t.Fatalf("flags: %v", fl)
	}
	k := flagByReason(t, fl, "duplicate_kyc")
	if k["severity"] != "high" || k["customer_uuid"] != a2.UUID || k["hold"] != "none" {
		t.Fatalf("kyc flag: %v", k)
	}
	flagByReason(t, fl, "duplicate_shared_email")
	flagByReason(t, fl, "duplicate_shared_contact")
	if inputs := k["inputs"].(map[string]any); inputs["other_customer_uuid"] != a1.UUID || len(inputs) != 2 {
		t.Fatalf("inputs: %v", inputs)
	}

	// Shop B sees nothing of it, and cannot open or resolve it.
	if fb := flags(t, e, ownerB, ""); len(fb) != 0 {
		t.Fatalf("tenant B sees %v", fb)
	}
	id := k["uuid"].(string)
	if r := e.Call(t, ownerB, "GET", fraudPath+"/flags/"+id, "", nil); r.Status != 404 {
		t.Fatalf("B reads A's flag: %d", r.Status)
	}
	if r := e.Call(t, ownerB, "POST", fraudPath+"/flags/"+id+"/resolve", "", map[string]any{"resolution": "dismissed", "note": "x"}); r.Status != 404 {
		t.Fatalf("B resolves A's flag: %d", r.Status)
	}
	if fa := flags(t, e, ownerA, "?status=open"); len(fa) != 3 {
		t.Fatal("B changed A's flags")
	}
	// Running again changes nothing.
	if res, _ := e.Fraud.Scan(context.Background()); res.Flags != 0 {
		t.Fatalf("second scan raised %d", res.Flags)
	}
	if rows := e.Count(t, `SELECT count(*) FROM fraud_flags WHERE tenant_id = $1`, e.B.ID); rows != 0 {
		t.Fatalf("flags written for tenant B: %d", rows)
	}
}

// Nothing a flag stores, sends or logs holds a phone number, an e-mail address or a masked KYC value.
func TestFlagsEventsAndLogsHoldNoPersonalData(t *testing.T) {
	e := New(t)
	e.Withdrawal.Risk = e.Fraud
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	staff := e.Staff(t, e.A, "s@a.test", "counter_staff")
	rcv := newReceiver(t)
	addEndpoint(t, e, owner, rcv.url(), webhooks.EventFraudRaised)

	c1 := e.Customer(t, e.A, "9876550001")
	c2 := e.Customer(t, e.A, "9876550002")
	seedIdentity(t, e, c1.UUID, "private.person@example.test", "XXXXXX999Z", "7777")
	seedIdentity(t, e, c2.UUID, "private.person@example.test", "XXXXXX999Z", "7777")
	e.Fund(t, staff, c1, "gold", 6_000_000)
	cr := e.Call(t, c1, "POST", "/v1/withdrawals", Key("w"), wd("gold", 10_000, "cash"))
	if cr.Status != 201 {
		t.Fatalf("request: %d %v", cr.Status, cr.Body)
	}
	if _, err := e.Fraud.Scan(context.Background()); err != nil {
		t.Fatal(err)
	}
	e.Events.Settle(t)

	var dump strings.Builder
	for _, q := range []string{
		`SELECT detail::text FROM fraud_flags`, `SELECT inputs::text || note FROM fraud_decisions`,
		`SELECT payload::text FROM events WHERE event_type LIKE 'fraud.%'`, `SELECT payload::text FROM webhook_deliveries WHERE event_type LIKE 'fraud.%'`,
		`SELECT detail::text FROM audit_logs WHERE action LIKE 'fraud%'`,
	} {
		rows, err := e.DB.Admin.Query(context.Background(), q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var s string
			_ = rows.Scan(&s)
			dump.WriteString(s + "\n")
		}
		rows.Close()
	}
	for _, r := range rcv.requests() {
		dump.Write(r.Body)
	}
	dump.WriteString(e.ConfigLog.String())
	text := dump.String()
	if !strings.Contains(text, "flag_uuid") || !strings.Contains(text, "duplicate_kyc") {
		t.Fatalf("the dump holds no flag, the test checks nothing: %.300s", text)
	}
	for _, bad := range []string{"9876550001", "9876550002", "private.person", "@example.test", "XXXXXX999Z", "999Z", "7777"} {
		if strings.Contains(text, bad) {
			t.Errorf("personal data %q leaked into a flag, decision, event, webhook or log", bad)
		}
	}
}

// The tenant hears of a flag on its own webhook endpoint, signed, with a payload of ids and codes; another tenant's
// endpoint hears nothing.
func TestFlagAlertReachesOnlyTheOwnTenantsWebhook(t *testing.T) {
	e := New(t)
	e.Withdrawal.Risk = e.Fraud
	ownerA := e.Staff(t, e.A, "owner@a.test", "owner")
	ownerB := e.Staff(t, e.B, "owner@b.test", "owner")
	staff := e.Staff(t, e.A, "s@a.test", "counter_staff")
	rcvA, rcvB := newReceiver(t), newReceiver(t)
	_, secretA := addEndpoint(t, e, ownerA, rcvA.url(), webhooks.EventFraudRaised, webhooks.EventFraudResolved)
	addEndpoint(t, e, ownerB, rcvB.url())
	cust := e.Customer(t, e.A, "9876560001")
	e.Fund(t, staff, cust, "gold", 6_000_000)

	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 9000, "cash"))
	e.Events.Settle(t)
	reqs := rcvA.requests()
	if len(reqs) != 1 {
		t.Fatalf("tenant A's endpoint got %d requests", len(reqs))
	}
	h := reqs[0].Header
	if err := webhooks.Verify(secretA, h.Get(webhooks.HeaderTimestamp), h.Get(webhooks.HeaderSignature), reqs[0].Body, e.Clock.Now(), time.Hour); err != nil {
		t.Fatalf("signature: %v", err)
	}
	var env struct {
		Type string         `json:"type"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(reqs[0].Body, &env); err != nil {
		t.Fatal(err)
	}
	if env.Type != "fraud.flag.raised" || env.Data["reason"] != "withdrawal_recent_buy" || env.Data["rule"] != "unusual_withdrawal" ||
		env.Data["subject_uuid"] != cr.Str("uuid") || env.Data["customer_uuid"] != cust.UUID || env.Data["hold"] != true || env.Data["flag_uuid"] == "" {
		t.Fatalf("envelope: %s", reqs[0].Body)
	}
	if len(rcvB.requests()) != 0 {
		t.Fatal("tenant B's endpoint heard of tenant A's flag")
	}
	// The resolution is announced too.
	e.Call(t, ownerA, "POST", fraudPath+"/flags/"+env.Data["flag_uuid"].(string)+"/resolve", "", map[string]any{"resolution": "dismissed", "note": "ok"})
	e.Events.Settle(t)
	if got := rcvA.requests(); len(got) != 2 || !strings.Contains(string(got[1].Body), "fraud.flag.resolved") {
		t.Fatalf("resolution notice: %d requests", len(got))
	}
	if len(rcvB.requests()) != 0 {
		t.Fatal("tenant B heard of A's resolution")
	}
}

func TestReviewWorkflowRecordsDecisionsAuditAndRoles(t *testing.T) {
	e, _, owner, cust := fraudWorld(t, "9876530005")
	counterStaff := e.Staff(t, e.A, "c@a.test", "counter_staff")
	e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 9000, "cash"))
	e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 100, "cash"))
	f := flagByReason(t, flags(t, e, owner, ""), "withdrawal_recent_buy")
	id := f["uuid"].(string)

	// Only the owner reviews.
	for _, s := range []Session{counterStaff, cust} {
		if r := e.Call(t, s, "GET", fraudPath+"/flags", "", nil); r.Status != 403 {
			t.Errorf("list as %s = %d", s.Principal.Type, r.Status)
		}
	}
	if r := e.CallTenant(t, e.A, "", "GET", fraudPath+"/flags", "", nil); r.Status != 401 {
		t.Errorf("list without a token = %d", r.Status)
	}

	// Bad input.
	for name, body := range map[string]map[string]any{
		"no note": {"resolution": "dismissed", "note": "  "}, "bad resolution": {"resolution": "closed", "note": "x"},
		"long note": {"resolution": "dismissed", "note": strings.Repeat("x", 1001)},
	} {
		if r := e.Call(t, owner, "POST", fraudPath+"/flags/"+id+"/resolve", "", body); r.Status != 400 {
			t.Errorf("%s = %d", name, r.Status)
		}
	}
	if r := e.Call(t, owner, "GET", fraudPath+"/flags/not-a-uuid", "", nil); r.Status != 404 {
		t.Errorf("bad uuid = %d", r.Status)
	}
	if r := e.Call(t, owner, "GET", fraudPath+"/flags?status=weird", "", nil); r.Status != 400 {
		t.Errorf("bad status = %d", r.Status)
	}
	if n := e.Count(t, `SELECT count(*) FROM fraud_flags WHERE status <> 'open'`); n != 0 {
		t.Fatal("a refused call changed a flag")
	}

	rs := e.Call(t, owner, "POST", fraudPath+"/flags/"+id+"/resolve", "", map[string]any{"resolution": "confirmed", "note": "  looks bad  "})
	if rs.Status != 200 || rs.Str("resolution_note") != "looks bad" {
		t.Fatalf("resolve: %d %v", rs.Status, rs.Body)
	}
	if r := e.Call(t, owner, "POST", fraudPath+"/flags/"+id+"/resolve", "", map[string]any{"resolution": "dismissed", "note": "changed my mind"}); r.Status != 409 || r.ErrCode() != "already_resolved" {
		t.Fatalf("second resolve: %d %v", r.Status, r.Body)
	}
	got := e.Call(t, owner, "GET", fraudPath+"/flags/"+id, "", nil)
	ds, _ := got.Body["decisions"].([]any)
	if got.Str("status") != "confirmed" || got.Str("hold") != "blocked" || len(ds) != 2 {
		t.Fatalf("flag: %v", got.Body)
	}
	raised, resolved := ds[0].(map[string]any), ds[1].(map[string]any)
	if raised["decision"] != "raised" || raised["actor_type"] != "system" || raised["hold"] != "held" || raised["reason_code"] != "withdrawal_recent_buy" ||
		raised["rule_version"].(float64) != 1 || raised["settings_version"].(float64) != 0 || raised["inputs"] == nil {
		t.Fatalf("raised decision: %v", raised)
	}
	if resolved["decision"] != "confirmed" || resolved["actor_type"] != "staff" || resolved["hold"] != "blocked" || resolved["note"] != "looks bad" {
		t.Fatalf("resolved decision: %v", resolved)
	}
	var actor, detail string
	if err := e.DB.Admin.QueryRow(context.Background(),
		`SELECT actor_type, detail::text FROM audit_logs WHERE action = 'fraud_flag.confirmed'`).Scan(&actor, &detail); err != nil || actor != "staff" || !strings.Contains(detail, id) {
		t.Fatalf("audit row: %q %q %v", actor, detail, err)
	}
	if n := e.Count(t, `SELECT count(*) FROM fraud_decisions d JOIN staff_users s ON s.id = d.actor_id WHERE s.email = 'owner@a.test'`); n != 1 {
		t.Fatalf("the staff decision must name the owner: %d", n)
	}

	// Filters and paging.
	if n := len(flags(t, e, owner, "?status=open")); n != 0 {
		t.Errorf("open: %d", n)
	}
	if n := len(flags(t, e, owner, "?status=confirmed&rule=unusual_withdrawal&customer="+cust.UUID)); n != 1 {
		t.Errorf("confirmed: %d", n)
	}
	for i := 0; i < 3; i++ {
		if _, err := e.DB.Admin.Exec(context.Background(),
			`INSERT INTO fraud_flags (tenant_id, rule, severity, reason_code, rule_version, settings_version, dedup_key, detail)
			 VALUES ($1, 'velocity', 'low', 'velocity_daily_buy', 1, 0, $2, '{}')`, e.A.ID, Key("seed")); err != nil {
			t.Fatal(err)
		}
	}
	p1 := e.Call(t, owner, "GET", fraudPath+"/flags?limit=2", "", nil)
	items1 := p1.Body["items"].([]any)
	cur, _ := p1.Body["next_cursor"].(string)
	if len(items1) != 2 || cur == "" {
		t.Fatalf("page 1: %v", p1.Body)
	}
	p2 := e.Call(t, owner, "GET", fraudPath+"/flags?limit=2&cursor="+cur, "", nil)
	items2 := p2.Body["items"].([]any)
	if len(items2) != 2 || items1[1].(map[string]any)["uuid"] == items2[0].(map[string]any)["uuid"] {
		t.Fatalf("page 2: %v", p2.Body)
	}
	if _, more := p2.Body["next_cursor"]; more {
		t.Fatal("the last page has no cursor")
	}
}

func TestSettingsAreVersionedValidatedAndNeverRewritten(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	ownerB := e.Staff(t, e.B, "owner@b.test", "owner")
	counterStaff := e.Staff(t, e.A, "c@a.test", "counter_staff")

	def := e.Call(t, owner, "GET", fraudPath+"/settings", "", nil)
	if def.Status != 200 || def.Int("version") != 0 || def.Body["default"] != true {
		t.Fatalf("defaults: %d %v", def.Status, def.Body)
	}
	if r := e.Call(t, counterStaff, "PUT", fraudPath+"/settings", "", map[string]any{"settings": map[string]any{}}); r.Status != 403 {
		t.Fatalf("counter staff saves limits: %d", r.Status)
	}
	// A bad limit is refused and saves nothing.
	if r := e.Call(t, owner, "PUT", fraudPath+"/settings", "", map[string]any{"settings": map[string]any{"velocity": map[string]any{"window_minutes": 0}}}); r.Status != 400 {
		t.Fatalf("bad limit: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM fraud_settings`); n != 0 {
		t.Fatal("a refused save left a row")
	}
	// A field left out takes its default.
	v1 := e.Call(t, owner, "PUT", fraudPath+"/settings", "", map[string]any{"settings": map[string]any{"withdrawal": map[string]any{
		"enabled": true, "gold_large_mg": 50_000, "silver_large_mg": 1_000_000, "recent_buy_hours": 12, "recent_buy_percent": 60, "hold": false}}, "note": "stricter"})
	if v1.Status != 200 || v1.Int("version") != 1 || v1.Body["default"] != false {
		t.Fatalf("v1: %d %v", v1.Status, v1.Body)
	}
	st := v1.Body["settings"].(map[string]any)
	if st["velocity"].(map[string]any)["max_transactions"].(float64) != 10 || st["withdrawal"].(map[string]any)["gold_large_mg"].(float64) != 50_000 {
		t.Fatalf("settings: %v", st)
	}
	v2 := e.Call(t, owner, "PUT", fraudPath+"/settings", "", map[string]any{"settings": st, "note": "again"})
	if v2.Int("version") != 2 {
		t.Fatalf("v2: %v", v2.Body)
	}
	h := e.Call(t, owner, "GET", fraudPath+"/settings/history", "", nil)
	items := h.Body["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["version"].(float64) != 2 || items[1].(map[string]any)["version"].(float64) != 1 || items[1].(map[string]any)["note"] != "stricter" {
		t.Fatalf("history: %v", h.Body)
	}
	if cur := e.Call(t, owner, "GET", fraudPath+"/settings", "", nil); cur.Int("version") != 2 {
		t.Fatalf("current: %v", cur.Body)
	}
	// Tenant B still has the defaults.
	if b := e.Call(t, ownerB, "GET", fraudPath+"/settings", "", nil); b.Int("version") != 0 {
		t.Fatalf("tenant B limits: %v", b.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'fraud_settings.save'`); n != 2 {
		t.Fatalf("audit rows: %d", n)
	}
	// Neither a version nor a decision can be rewritten or removed by the application.
	ctx := context.Background()
	for _, q := range []string{
		`UPDATE fraud_settings SET note = 'x'`, `DELETE FROM fraud_settings`, `UPDATE fraud_decisions SET note = 'x'`, `DELETE FROM fraud_decisions`,
		`TRUNCATE fraud_decisions`, `DELETE FROM fraud_flags`,
	} {
		if err := e.appExec(ctx, e.A, q); err == nil {
			t.Errorf("the application role ran %q", q)
		}
	}
}

// appExec runs a statement as the application role inside tenant t's transaction.
func (e *Env) appExec(ctx context.Context, tn testutil.Tenant, sql string) error {
	return e.DB.App.WithTenantTx(e.Ctx(tn), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, sql)
		return err
	})
}

// A check that cannot run never stops a customer from asking. The request is made and no flag appears.
func TestAFailingCheckNeverBreaksTheRequest(t *testing.T) {
	e, _, owner, cust := fraudWorld(t, "9876530006")
	if _, err := e.DB.Admin.Exec(context.Background(),
		`INSERT INTO fraud_settings (tenant_id, version, settings) VALUES ($1, 1, '{"velocity": "not an object"}')`, e.A.ID); err != nil {
		t.Fatal(err)
	}
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 9000, "cash"))
	if cr.Status != 201 || cr.Str("status") != "requested" {
		t.Fatalf("a broken check stopped the request: %d %v", cr.Status, cr.Body)
	}
	if n := len(flags(t, e, owner, "")); n != 0 {
		t.Fatalf("flags: %d", n)
	}
	if !strings.Contains(e.ConfigLog.String(), "fraud check failed and was skipped") {
		t.Fatal("the failure must be logged")
	}
	if e.Count(t, `SELECT count(*) FROM withdrawal_requests`) != 1 {
		t.Fatal("the request row is missing")
	}
}
