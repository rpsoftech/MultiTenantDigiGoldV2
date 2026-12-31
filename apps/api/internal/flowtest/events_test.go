package flowtest

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/eventstest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

// codeEvents are the delivery events of one type, oldest first, as their payload text.
func (e *Env) codeEvents(t *testing.T, eventType string) []string {
	t.Helper()
	rows, err := e.DB.Admin.Query(context.Background(), `SELECT payload::text FROM events WHERE event_type = $1 ORDER BY id`, eventType)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func TestCounterCodeIsQueuedNotSentInTheRequest(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500101")
	before := len(e.Notify.Codes) // read without Flush on purpose: nothing may arrive by itself

	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	if cr.Status != 201 {
		t.Fatalf("%d %v", cr.Status, cr.Body)
	}
	if len(e.Notify.Codes) != before {
		t.Fatal("the code was sent inside the request")
	}
	evs := e.codeEvents(t, "otp.counter_credit")
	if len(evs) != 1 {
		t.Fatalf("%d delivery events", len(evs))
	}
	var p map[string]string
	if err := json.Unmarshal([]byte(evs[0]), &p); err != nil || len(p) != 1 || p["challenge_id"] == "" {
		t.Fatalf("payload %s must hold only the challenge id (%v)", evs[0], err)
	}
	// The consumer delivers it, once, and the code leaves Redis.
	e.Events.Settle(t)
	if e.Notify.CodeCount(notify.PurposeCounterCredit) != 1 {
		t.Fatal("the code was not delivered")
	}
	if _, found, _ := e.Events.Store.Get(context.Background(), p["challenge_id"]); found {
		t.Fatal("the code is still in Redis after it was delivered")
	}
	sent, _ := e.Notify.LastCode()
	if sent.Phone != "9876500101" || sent.Purpose != notify.PurposeCounterCredit {
		t.Fatalf("sent %+v", sent)
	}
	// The code the customer got is the one that confirms.
	cf := e.Call(t, staff, "POST", "/v1/counter/credits/"+cr.Str("uuid")+"/confirm", "", map[string]any{"otp": sent.OTP})
	if cf.Status != 200 {
		t.Fatalf("confirm %d %v", cf.Status, cf.Body)
	}
}

func TestCounterCreateIs502WhenTheCodeCannotBeHeld(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500102")
	_ = e.Events.Redis.Close()
	r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	if r.Status != 502 || r.ErrCode() != "otp_send_failed" {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM counter_credit_requests`); n != 0 {
		t.Fatalf("%d requests stored for a code nobody can receive", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM events WHERE event_type = 'otp.counter_credit'`); n != 0 {
		t.Fatalf("%d delivery events", n)
	}
}

func TestWithdrawalCodeIsDeliveredByEventAndStillInTheResponse(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500103")
	e.Fund(t, staff, cust, "gold", 6_000_000)
	before := len(e.Notify.Codes)

	r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"),
		map[string]any{"metal": "gold", "quantity_mg": 100, "payout_type": "cash"})
	if r.Status != 201 || r.Str("otp") == "" {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	if len(e.Notify.Codes) != before {
		t.Fatal("the code was sent inside the request")
	}
	if e.Notify.CodeCount(notify.PurposeWithdrawal) != 1 {
		t.Fatal("the code was not delivered by the consumer")
	}
	sent, _ := e.Notify.LastCode()
	if sent.OTP != r.Str("otp") || sent.Phone != "9876500103" {
		t.Fatalf("delivered %+v, response code differs", sent)
	}
}

func TestWithdrawalReplayQueuesNoSecondCode(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500104")
	e.Fund(t, staff, cust, "gold", 6_000_000)
	key := Key("w")
	body := map[string]any{"metal": "gold", "quantity_mg": 100, "payout_type": "cash"}
	first := e.Call(t, cust, "POST", "/v1/withdrawals", key, body)
	again := e.Call(t, cust, "POST", "/v1/withdrawals", key, body)
	if first.Status != 201 || again.Status != 200 || again.Str("otp") != "" {
		t.Fatalf("first %d / again %d %v", first.Status, again.Status, again.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM events WHERE event_type = 'otp.withdrawal'`); n != 1 {
		t.Fatalf("%d withdrawal delivery events", n)
	}
	if e.Notify.CodeCount(notify.PurposeWithdrawal) != 1 {
		t.Fatal("the replay sent a second code")
	}
}

func TestWithdrawalStillWorksWhenTheCodeCannotBeHeld(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500105")
	e.Fund(t, staff, cust, "gold", 6_000_000)
	_ = e.Events.Redis.Close()
	// The customer gets the code in the response, so a lost message costs the message and nothing else.
	r := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"),
		map[string]any{"metal": "gold", "quantity_mg": 100, "payout_type": "cash"})
	if r.Status != 201 || r.Str("otp") == "" {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM events WHERE event_type = 'otp.withdrawal'`); n != 0 {
		t.Fatalf("%d delivery events for a code that was never held", n)
	}
}

func TestSecretScanCatchesLeaks(t *testing.T) {
	cases := []struct {
		name    string
		payload string
		secrets []string
		leak    bool
	}{
		{"clean", `{"challenge_id":"0f8fad5b-d9cb-469f-a165-70867728950e"}`, []string{"482913", "tok_abc"}, false},
		{"code value", `{"challenge_id":"x","note":"use 482913"}`, []string{"482913"}, true},
		{"unknown six digits", `{"note":"654321"}`, nil, true},
		{"token value", `{"note":"tok_abc"}`, []string{"tok_abc"}, true},
		{"password field", `{"Password":"x"}`, nil, true},
		{"otp field", `{"otp":"x"}`, nil, true},
		{"nested token field", `{"a":{"refresh_token":"x"}}`, nil, true},
		{"an amount or a weight is not a code", `{"amount_paise": 600000, "quantity_mg":100000}`, nil, false},
		{"six digits as text under an amount name", `{"amount_paise":"654321"}`, nil, true},
		{"six digits under another number", `{"reference": 654321}`, nil, true},
		{"uuid digits are not a code", `{"challenge_id":"12345678-1234-1234-1234-123456789012"}`, nil, false},
	}
	for _, c := range cases {
		if got := len(eventstest.Leaks(c.payload, c.secrets...)) > 0; got != c.leak {
			t.Errorf("%s: leak = %v, want %v", c.name, got, c.leak)
		}
	}
}
