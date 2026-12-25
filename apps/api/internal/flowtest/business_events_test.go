package flowtest

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sip"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/webhooks"
)

// The webhook events for sales, SIPs, withdrawals and KYC (docs/webhooks.md).

var businessTypes = []string{"purchase.completed", "purchase.refunded", "counter_credit.completed", "sip.executed", "sip.failed",
	"withdrawal.completed", "kyc.verified"}

// businessKeys is the exact contract of the data of each type.
var businessKeys = map[string]string{
	"purchase.completed":       "amount_paise completed_at customer_uuid metal purchase_uuid quantity_mg transaction_uuid",
	"purchase.refunded":        "amount_paise customer_uuid metal payment_uuid purchase_uuid refunded_at",
	"counter_credit.completed": "amount_paise completed_at credit_uuid customer_uuid metal quantity_mg transaction_uuid",
	"sip.executed":             "amount_paise customer_uuid executed_at metal quantity_mg sip_uuid transaction_uuid",
	"sip.failed":               "amount_paise customer_uuid failed_at metal outcome scheduled_for sip_uuid",
	"withdrawal.completed":     "completed_at customer_uuid metal quantity_mg transaction_uuid withdrawal_uuid",
	"kyc.verified":             "customer_uuid tier verified_at",
}

type hookBody struct {
	ID       string         `json:"id"`
	Type     string         `json:"type"`
	TenantID string         `json:"tenant_id"`
	Data     map[string]any `json:"data"`
}

// hooks returns the bodies a receiver got, by event type.
func hooks(t *testing.T, r *receiver) map[string][]hookBody {
	t.Helper()
	out := map[string][]hookBody{}
	for _, req := range r.requests() {
		var b hookBody
		if err := json.Unmarshal(req.Body, &b); err != nil {
			t.Fatal(err)
		}
		if b.ID != req.Header.Get(webhooks.HeaderID) || b.Type != req.Header.Get(webhooks.HeaderEvent) {
			t.Fatalf("envelope %+v does not match headers %v", b, req.Header)
		}
		out[b.Type] = append(out[b.Type], b)
	}
	return out
}

func (e *Env) eventCount(t *testing.T, eventType string) int {
	t.Helper()
	return e.Count(t, `SELECT count(*) FROM events WHERE event_type = $1`, eventType)
}

// wantAllHandled fails when a business event is still open or ended failed: a type nobody handles would.
func (e *Env) wantAllHandled(t *testing.T) {
	t.Helper()
	e.Events.Settle(t)
	if n := e.Count(t, `SELECT count(*) FROM events WHERE event_type = ANY($1) AND (processed_at IS NULL OR failed_at IS NOT NULL OR attempts <> 1)`,
		businessTypes); n != 0 {
		t.Fatalf("%d business events were not handled at the first try", n)
	}
}

func dataKeys(d map[string]any) string {
	var k []string
	for name := range d {
		k = append(k, name)
	}
	sort.Strings(k)
	return strings.Join(k, " ")
}

func (e *Env) sipFake(t *testing.T) *sip.Fake {
	t.Helper()
	c, err := e.SIP.Collectors.Get("fake")
	if err != nil {
		t.Fatal(err)
	}
	return c.(*sip.Fake)
}

func (e *Env) tickSIPs(t *testing.T) {
	t.Helper()
	if _, err := e.SIP.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// nextSIPRun moves the clock to the next debit of the SIP and returns that time.
func (e *Env) nextSIPRun(t *testing.T, sipUUID string) {
	t.Helper()
	var at time.Time
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT COALESCE(
		(SELECT min(r.scheduled_for) FROM sip_runs r JOIN sips s ON s.id = r.sip_id WHERE s.uuid = $1::uuid AND r.outcome = 'scheduled'),
		(SELECT next_run_at FROM sips WHERE uuid = $1::uuid))`, sipUUID).Scan(&at); err != nil {
		t.Fatal(err)
	}
	e.Clock.Advance(at.Sub(e.Clock.Now()) + time.Minute)
}

func TestBusinessEventsReachOnlySubscribedEndpointsOnceAndWithoutPersonalData(t *testing.T) {
	w := newPurchaseWorld(t)
	e, cust := w.e, w.cust
	e.seedTerms(t, termsV)
	const phone = "9876540001" // of newPurchaseWorld
	if _, err := e.DB.Admin.Exec(context.Background(),
		`UPDATE customers SET kyc_tier = 'none', kyc_provider = NULL, kyc_verified_at = NULL, first_name = 'Meenakshi',
		 last_name = 'Venkataraman', email = 'meena@example.test' WHERE uuid = $1::uuid`, cust.UUID); err != nil {
		t.Fatal(err)
	}
	owner, ownerB := e.Staff(t, e.A, "owner@a.test", "owner"), e.Staff(t, e.B, "owner@b.test", "owner")
	staff := e.Staff(t, e.A, "s@a.test", "counter_staff")
	all, other, shopB := newReceiver(t), newReceiver(t), newReceiver(t)
	addEndpoint(t, e, owner, all.url(), businessTypes...)
	addEndpoint(t, e, owner, other.url(), "event.failed")
	addEndpoint(t, e, ownerB, shopB.url(), businessTypes...)

	// KYC, and the same call again.
	kycKey := Key("kyc")
	for i := 0; i < 2; i++ {
		if r := e.Call(t, cust, "POST", "/v1/kyc/verifications", kycKey, kycBody(panA)); r.Status >= 300 || r.Str("status") != "verified" {
			t.Fatalf("kyc: %d %v", r.Status, r.Body)
		}
	}

	// A counter credit, confirmed twice.
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	code, _ := e.Notify.LastCode()
	var creditTxn string
	for i := 0; i < 2; i++ {
		r := e.Call(t, staff, "POST", "/v1/counter/credits/"+cr.Str("uuid")+"/confirm", "", map[string]any{"otp": code.OTP})
		if r.Status != 200 {
			t.Fatalf("confirm: %d %v", r.Status, r.Body)
		}
		creditTxn = r.Str("transaction_uuid")
	}

	// A withdrawal, completed twice.
	wr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 400, "cash"))
	if wr.Status != 201 {
		t.Fatalf("withdrawal: %d %v", wr.Status, wr.Body)
	}
	base := "/v1/withdrawals/" + wr.Str("uuid")
	e.Call(t, staff, "POST", base+"/accept", "", nil)
	var withdrawalTxn string
	for i := 0; i < 2; i++ {
		r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": wr.Str("otp")})
		if r.Status != 200 {
			t.Fatalf("complete: %d %v", r.Status, r.Body)
		}
		withdrawalTxn = r.Str("transaction_uuid")
	}

	// An online purchase, reported by the gateway twice and confirmed by the customer as well.
	p := w.open(t)
	captured := payment("pay_ev1", p.Str("order_id"), purchaseAmount, e.Clock.Now())
	w.mustWebhook(t, rzpEvent("payment.captured", captured))
	w.mustWebhook(t, rzpEvent("payment.captured", captured))
	e.Gateway.SetPayment(gatewayCaptured("pay_ev1", p.Str("order_id"), e.Clock.Now()))
	if r := e.Call(t, cust, "POST", "/v1/purchases/"+p.Str("uuid")+"/confirm", "", w.confirmBody(p.Str("order_id"), "pay_ev1")); r.Status != 200 {
		t.Fatalf("confirm purchase: %d %v", r.Status, r.Body)
	}

	// A second payment on the paid order is returned by the worker. Nothing is "refunded" while it is only asked for.
	second := payment("pay_ev2", p.Str("order_id"), purchaseAmount, e.Clock.Now())
	w.mustWebhook(t, rzpEvent("payment.captured", second))
	if n := e.eventCount(t, "purchase.refunded"); n != 0 {
		t.Fatalf("%d refunded events before the refund was made", n)
	}
	e.Events.Settle(t)
	var refundID string
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT provider_refund_id FROM purchase_payments WHERE provider_payment_id = 'pay_ev2'`).Scan(&refundID); err != nil {
		t.Fatal(err)
	}
	w.mustWebhook(t, rzpEvent("payment.captured", second))
	w.mustWebhook(t, rzpRefundEvent("refund.processed", refundID, "pay_ev2", purchaseAmount))

	// A SIP: one debit that works and one that is refused, and ticks that find nothing left to do.
	made := e.Call(t, cust, "POST", "/v1/sips", Key("sip"), map[string]any{"metal": "gold", "amount_paise": 50_000, "frequency": "daily", "run_time": "10:00"})
	if made.Status != 201 {
		t.Fatalf("sip: %d %v", made.Status, made.Body)
	}
	e.nextSIPRun(t, made.Str("uuid"))
	e.tickSIPs(t)
	e.tickSIPs(t)
	e.sipFake(t).Script = func(sip.ChargeRequest, int) (sip.ChargeResult, error) {
		return sip.ChargeResult{Status: sip.ChargeFailed, FailureCode: "insufficient_funds"}, nil
	}
	e.nextSIPRun(t, made.Str("uuid"))
	e.tickSIPs(t)
	e.tickSIPs(t)

	e.wantAllHandled(t)

	got := hooks(t, all)
	for _, typ := range businessTypes {
		if n := e.eventCount(t, typ); n != 1 {
			t.Errorf("%s: %d events, want 1", typ, n)
		}
		if len(got[typ]) != 1 {
			t.Errorf("%s: %d deliveries to the subscribed endpoint, want 1", typ, len(got[typ]))
		}
	}
	if t.Failed() {
		t.FailNow()
	}
	if len(other.requests()) != 0 || len(shopB.requests()) != 0 {
		t.Fatalf("%d requests to an endpoint that did not ask, %d to another shop", len(other.requests()), len(shopB.requests()))
	}

	var (
		ids     []string
		payUUID string
	)
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT uuid::text FROM purchase_payments WHERE provider_payment_id = 'pay_ev2'`).Scan(&payUUID); err != nil {
		t.Fatal(err)
	}
	for _, typ := range businessTypes {
		b := got[typ][0]
		if b.TenantID != e.A.UUID {
			t.Errorf("%s: tenant %s", typ, b.TenantID)
		}
		if keys := dataKeys(b.Data); keys != businessKeys[typ] {
			t.Errorf("%s: data fields %q, want %q", typ, keys, businessKeys[typ])
		}
		if b.Data["customer_uuid"] != cust.UUID {
			t.Errorf("%s: customer %v", typ, b.Data["customer_uuid"])
		}
		for name, v := range b.Data {
			if strings.HasSuffix(name, "_at") || name == "scheduled_for" {
				s, _ := v.(string)
				if _, err := time.Parse(time.RFC3339Nano, s); err != nil || !strings.HasSuffix(s, "Z") {
					t.Errorf("%s: %s = %v is not a UTC time", typ, name, v)
				}
			}
		}
		ids = append(ids, b.ID)
	}
	if n := e.Count(t, `SELECT count(*) FROM events WHERE uuid::text = ANY($1)`, ids); n != len(businessTypes) {
		t.Errorf("event ids of the deliveries are not the ids of the events: %d", n)
	}
	for _, req := range all.requests() {
		noSecrets(t, "delivery body", string(req.Body), phone, "Meenakshi", "Venkataraman", "meena@", panA, maskA, "234F", code.OTP,
			wr.Str("otp"), "pay_ev", "order_", "rfnd", "fakepay", "mandate", "insufficient_funds", "duplicate payment")
	}

	want := func(typ string, fields map[string]any) {
		t.Helper()
		for k, v := range fields {
			if have := got[typ][0].Data[k]; fmt.Sprint(have) != fmt.Sprint(v) {
				t.Errorf("%s: %s = %v, want %v", typ, k, have, v)
			}
		}
	}
	// JSON numbers come back as float64.
	want("purchase.completed", map[string]any{"purchase_uuid": p.Str("uuid"), "metal": "gold", "amount_paise": float64(purchaseAmount), "quantity_mg": float64(1000)})
	want("purchase.refunded", map[string]any{"purchase_uuid": p.Str("uuid"), "payment_uuid": payUUID, "amount_paise": float64(purchaseAmount)})
	want("counter_credit.completed", map[string]any{"credit_uuid": cr.Str("uuid"), "transaction_uuid": creditTxn, "amount_paise": float64(600_000), "quantity_mg": float64(1000)})
	want("withdrawal.completed", map[string]any{"withdrawal_uuid": wr.Str("uuid"), "transaction_uuid": withdrawalTxn, "metal": "gold", "quantity_mg": float64(400)})
	want("sip.executed", map[string]any{"sip_uuid": made.Str("uuid"), "amount_paise": float64(50_000)})
	want("sip.failed", map[string]any{"sip_uuid": made.Str("uuid"), "amount_paise": float64(50_000), "outcome": "failed"})
	want("kyc.verified", map[string]any{"tier": "full"})
}

func TestBusinessEventKeepsItsIdOnEveryRetryAndNeedsNoEndpoint(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	staff := e.Staff(t, e.A, "s@a.test", "counter_staff")
	cust := e.Customer(t, e.A, "9876500001")

	// A shop with no endpoint: the event is handled and ends there.
	e.Fund(t, staff, cust, "gold", 600_000)
	e.wantAllHandled(t)
	if n := e.Count(t, `SELECT count(*) FROM webhook_deliveries`); n != 0 || e.eventCount(t, "counter_credit.completed") != 1 {
		t.Fatalf("%d deliveries without an endpoint", n)
	}

	rcv := newReceiver(t)
	rcv.status = func(n int) int {
		if n < 3 {
			return 500
		}
		return 200
	}
	addEndpoint(t, e, owner, rcv.url(), "counter_credit.completed")
	e.Fund(t, staff, cust, "gold", 600_000)
	e.wantAllHandled(t)

	reqs := rcv.requests()
	if len(reqs) != 3 {
		t.Fatalf("%d tries, want 3", len(reqs))
	}
	for _, r := range reqs[1:] {
		if r.Header.Get(webhooks.HeaderID) != reqs[0].Header.Get(webhooks.HeaderID) || string(r.Body) != string(reqs[0].Body) {
			t.Fatal("a retry changed the event id or the body")
		}
	}
	if n := e.Count(t, `SELECT count(*) FROM webhook_deliveries`); n != 1 {
		t.Fatalf("%d deliveries, want 1", n)
	}
}

// failCommit makes every transaction that writes a matching row fail when it commits, until the returned function is
// called. It tells whether two writes share a transaction: the whole transaction is lost, or neither is.
func (e *Env) failCommit(t *testing.T, table, ops, when string) func() {
	t.Helper()
	exec := func(sql string) {
		t.Helper()
		if _, err := e.DB.Admin.Exec(context.Background(), sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE OR REPLACE FUNCTION test_fail_commit() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'test: commit fails'; END $$`)
	exec(fmt.Sprintf(`CREATE CONSTRAINT TRIGGER test_fail_commit AFTER %s ON %s DEFERRABLE INITIALLY DEFERRED
		FOR EACH ROW WHEN (%s) EXECUTE FUNCTION test_fail_commit()`, ops, table, when))
	return func() { t.Helper(); exec(`DROP TRIGGER test_fail_commit ON ` + table) }
}

// rollsBack runs act twice: once with the event unable to commit and once with the change unable to commit. Each time
// neither the change (changed counts its rows) nor the event may be left.
func (e *Env) rollsBack(t *testing.T, eventType, table, ops, when, changed string, act func() int) {
	t.Helper()
	for name, trigger := range map[string][3]string{
		"the event fails":  {"events", "INSERT", fmt.Sprintf("NEW.event_type = '%s'", eventType)},
		"the change fails": {table, ops, when},
	} {
		restore := e.failCommit(t, trigger[0], trigger[1], trigger[2])
		if status := act(); status < 500 {
			t.Fatalf("%s, %s: the call answered %d", eventType, name, status)
		}
		restore()
		if n := e.Count(t, changed); n != 0 {
			t.Fatalf("%s, %s: the change stayed (%d rows)", eventType, name, n)
		}
		if n := e.eventCount(t, eventType); n != 0 {
			t.Fatalf("%s, %s: %d events were saved", eventType, name, n)
		}
	}
	if status := act(); status >= 300 {
		t.Fatalf("%s after the failures: %d", eventType, status)
	}
	if e.Count(t, changed) != 1 || e.eventCount(t, eventType) != 1 {
		t.Fatalf("%s: %d changes and %d events, want one of each", eventType, e.Count(t, changed), e.eventCount(t, eventType))
	}
}

func TestBusinessEventIsSavedWithTheChangeOrNotAtAll(t *testing.T) {
	w := newPurchaseWorld(t)
	e, cust := w.e, w.cust
	staff := e.Staff(t, e.A, "s@a.test", "counter_staff")

	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	code, _ := e.Notify.LastCode()
	e.rollsBack(t, "counter_credit.completed", "ledger_entries", "INSERT", "true", `SELECT count(*) FROM ledger_entries`, func() int {
		return e.Call(t, staff, "POST", "/v1/counter/credits/"+cr.Str("uuid")+"/confirm", "", map[string]any{"otp": code.OTP}).Status
	})

	wr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 400, "cash"))
	base := "/v1/withdrawals/" + wr.Str("uuid")
	e.Call(t, staff, "POST", base+"/accept", "", nil)
	e.rollsBack(t, "withdrawal.completed", "withdrawal_requests", "UPDATE", "NEW.status = 'completed'",
		`SELECT count(*) FROM withdrawal_requests WHERE status = 'completed'`, func() int {
			return e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": wr.Str("otp")}).Status
		})

	p := w.open(t)
	captured := rzpEvent("payment.captured", payment("pay_rb", p.Str("order_id"), purchaseAmount, e.Clock.Now()))
	e.rollsBack(t, "purchase.completed", "purchases", "UPDATE", "NEW.status = 'paid'", `SELECT count(*) FROM purchases WHERE status = 'paid'`,
		func() int { return w.mustWebhook(t, captured).Status })

	// A second payment is due back. The gateway's refund report cannot be recorded half.
	w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_rb2", p.Str("order_id"), purchaseAmount, e.Clock.Now())))
	report := rzpRefundEvent("refund.processed", "rfnd_rb", "pay_rb2", purchaseAmount)
	e.rollsBack(t, "purchase.refunded", "purchase_payments", "UPDATE", "NEW.status = 'refunded'",
		`SELECT count(*) FROM purchase_payments WHERE status = 'refunded'`, func() int { return w.mustWebhook(t, report).Status })
}

func TestKYCEventIsSavedWithTheTierOrNotAtAll(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	cust := e.unverified(t, "9876510001")
	full := `SELECT count(*) FROM customers WHERE kyc_tier = 'full'`
	e.rollsBack(t, "kyc.verified", "customers", "UPDATE", "NEW.kyc_tier = 'full'", full, func() int {
		e.Clock.Advance(3 * time.Minute) // the attempt a failed commit left pending has gone stale
		return e.Call(t, cust, "POST", "/v1/kyc/verifications", Key("kyc"), kycBody(panA)).Status
	})
}

func TestRefundedEventFollowsWhatTheGatewayConfirms(t *testing.T) {
	w := newPurchaseWorld(t)
	e := w.e
	owner := e.Staff(t, e.A, "o@a.test", "owner")
	rcv := newReceiver(t)
	addEndpoint(t, e, owner, rcv.url(), "purchase.refunded", "purchase.completed")
	p := w.open(t)

	// A failed attempt is nothing to report. A refund the gateway refuses is not "refunded".
	w.mustWebhook(t, rzpEvent("payment.failed", payment("pay_0", p.Str("order_id"), purchaseAmount, e.Clock.Now())))
	e.Gateway.SetRefundErr(gateway.ErrRejected)
	w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_1", p.Str("order_id"), purchaseAmount-1, e.Clock.Now())))
	e.Events.Settle(t)
	if n := e.eventCount(t, "purchase.refunded") + e.eventCount(t, "purchase.completed"); n != 0 {
		t.Fatalf("%d events for a failed payment and a refused refund", n)
	}

	// Staff retry and the gateway takes it: one event.
	path := "/v1/admin/purchases/" + p.Str("uuid") + "/retry-refund"
	e.Gateway.SetRefundErr(nil)
	if r := e.Call(t, owner, "POST", path, Key("r"), nil); r.Status != 200 {
		t.Fatalf("retry: %d %v", r.Status, r.Body)
	}
	e.Events.Settle(t)
	var first string
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT provider_refund_id FROM purchase_payments WHERE provider_payment_id = 'pay_1'`).Scan(&first); err != nil {
		t.Fatal(err)
	}
	if n := e.eventCount(t, "purchase.refunded"); n != 1 {
		t.Fatalf("%d events after the refund", n)
	}

	// The gateway reports that very refund as failed after all: no event, and late reports of it stay quiet.
	w.mustWebhook(t, rzpRefundEvent("refund.failed", first, "pay_1", purchaseAmount-1))
	w.mustWebhook(t, rzpRefundEvent("refund.processed", first, "pay_1", purchaseAmount-1))
	if n := e.eventCount(t, "purchase.refunded"); n != 1 {
		t.Fatalf("%d events after the refund failed", n)
	}

	// A new refund that is confirmed is reported again, as a new event about the same payment.
	if r := e.Call(t, owner, "POST", path, Key("r"), nil); r.Status != 200 {
		t.Fatalf("second retry: %d %v", r.Status, r.Body)
	}
	e.wantAllHandled(t)
	got := hooks(t, rcv)["purchase.refunded"]
	if len(got) != 2 || got[0].ID == got[1].ID || got[0].Data["payment_uuid"] != got[1].Data["payment_uuid"] {
		t.Fatalf("refunded deliveries: %+v", got)
	}
}
