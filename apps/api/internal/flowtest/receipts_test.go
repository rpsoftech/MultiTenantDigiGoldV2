package flowtest

import (
	"context"
	"errors"
	"testing"
)

// The receipt is saved as an event in the transaction of the money movement and sent later by the consumer.
func TestReceiptIsAnEventNotARequestSideEffect(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500031")
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 600_000, 0))
	code, _ := e.Notify.LastCode()
	path := "/v1/counter/credits/" + cr.Str("uuid") + "/confirm"
	cf := e.Call(t, staff, "POST", path, "", map[string]any{"otp": code.OTP})
	if cf.Status != 200 {
		t.Fatalf("%d %v", cf.Status, cf.Body)
	}

	// Right after the request nothing has been sent and no notification row exists yet; the event is waiting.
	if n := e.Count(t, `SELECT count(*) FROM notifications`); n != 0 {
		t.Fatalf("%d notification rows were written inside the request", n)
	}
	open := e.Count(t, `SELECT count(*) FROM events WHERE event_type = 'notification.send' AND processed_at IS NULL AND failed_at IS NULL`)
	if open != 1 {
		t.Fatalf("%d open notification events", open)
	}
	var payload string
	if err := e.DB.Admin.QueryRow(context.Background(),
		`SELECT payload::text FROM events WHERE event_type = 'notification.send'`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	if want := `{"kind": "receipt.counter_credit", "reference": "` + cf.Str("transaction_uuid") + `"}`; payload != want {
		t.Fatalf("payload %s, want %s", payload, want)
	}

	// The consumer sends it once, and a replayed confirmation raises no second event.
	if e.Notify.ReceiptCount() != 1 {
		t.Fatalf("receipts %d", e.Notify.ReceiptCount())
	}
	if again := e.Call(t, staff, "POST", path, "", map[string]any{"otp": code.OTP}); again.Status != 200 {
		t.Fatalf("replay %d", again.Status)
	}
	if e.Notify.ReceiptCount() != 1 || e.Count(t, `SELECT count(*) FROM events WHERE event_type = 'notification.send'`) != 1 {
		t.Fatal("a replay raised a second receipt")
	}
	var provider, status, recipient string
	if err := e.DB.Admin.QueryRow(context.Background(),
		`SELECT provider, status, recipient_masked FROM notifications`).Scan(&provider, &status, &recipient); err != nil {
		t.Fatal(err)
	}
	if provider != "recorder" || status != "sent" || recipient != "******0031" {
		t.Fatalf("row %s %s %s", provider, status, recipient)
	}
}

func TestReceiptThatCannotBeSentLeavesTheMoneyMovementAlone(t *testing.T) {
	e := New(t)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.Customer(t, e.A, "9876500032")
	e.Notify.FailReceipt = errors.New("provider down")
	if q := e.Fund(t, staff, cust, "gold", 600_000); q != 1000 {
		t.Fatalf("funded %d", q)
	}
	_ = e.Notify.ReceiptCount() // lets the consumer run until the event has used its tries
	var status string
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT status FROM notifications`).Scan(&status); err != nil || status != "failed" {
		t.Fatalf("notification %q (%v)", status, err)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 1000 {
		t.Fatalf("balance %d", got)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'notification_send_failed'`); n != 1 {
		t.Fatalf("%d audit rows", n)
	}
}
