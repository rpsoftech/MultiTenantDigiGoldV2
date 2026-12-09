package notifydelivery_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/eventstest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notifydelivery"
)

// The notification.send payload is an external contract (docs/events.md, version 1). These are its exact shapes: a
// renamed or removed field fails here, and the fix is a new event version, not an edit of this test.
func TestNotificationPayloadShapeIsVersion1(t *testing.T) {
	tx := uuid.NewString()
	cust := uuid.NewString()
	cases := []struct {
		name string
		p    notifydelivery.Payload
		want string
	}{
		{"transaction backed", notifydelivery.Payload{Kind: "receipt.withdrawal", Reference: tx},
			`{"kind":"receipt.withdrawal","reference":"` + tx + `"}`},
		{"customer and params", notifydelivery.Payload{Kind: "sip.failed", CustomerUUID: cust, Params: map[string]string{"amount": "500"}},
			`{"kind":"sip.failed","customer_uuid":"` + cust + `","params":{"amount":"500"}}`},
	}
	for _, c := range cases {
		b, err := json.Marshal(c.p)
		if err != nil || string(b) != c.want {
			t.Errorf("%s: %s (%v), want %s", c.name, b, err, c.want)
		}
	}
}

// Every kind that can be queued produces a payload without secrets. A kind added later is covered at once, because
// the list comes from the templates. One time code kinds never travel in this event (the code is held in Redis), so
// they are skipped.
func TestEveryNotificationKindPayloadHasNoSecrets(t *testing.T) {
	r := newRig(t)
	n := 0
	for _, kind := range notify.Kinds() {
		tpl, _ := notify.TemplateOf(kind)
		if hasParam(tpl.Params, "otp") {
			continue
		}
		req := notifydelivery.Request{Kind: kind, CustomerUUID: r.custA, Params: map[string]string{}}
		if notify.TransactionBacked(kind) {
			req = notifydelivery.Request{Kind: kind, Reference: uuid.NewString()}
		} else {
			for _, p := range tpl.Params {
				req.Params[p] = "10.50"
			}
		}
		ref := r.send(t, r.a, req)
		var payload string
		if err := r.d.Admin.QueryRow(context.Background(), `SELECT payload::text FROM events WHERE uuid = $1::uuid`, ref.UUID).Scan(&payload); err != nil {
			t.Fatal(err)
		}
		if leaks := eventstest.Leaks(payload); len(leaks) > 0 {
			t.Errorf("kind %s: payload %s %v", kind, payload, leaks)
		}
		n++
	}
	if n < 5 {
		t.Fatalf("only %d kinds checked", n)
	}
}

func hasParam(list []string, p string) bool {
	for _, x := range list {
		if x == p {
			return true
		}
	}
	return false
}

// A payload no retry can fix is failed on the first try, with a reason, and is not retried until the limit.
func TestBadNotificationPayloadFailsAtOnce(t *testing.T) {
	r := newRig(t)
	r.handle(r.wa, r.mail)
	for name, payload := range map[string]map[string]any{
		"unknown kind": {"kind": "no.such.kind", "customer_uuid": uuid.NewString()},
		"bad uuid":     {"kind": "sip.failed", "customer_uuid": "not-a-uuid"},
		"wrong type":   {"kind": 42},
	} {
		ctx := db.WithTenantID(context.Background(), r.a.ID)
		var ref events.Ref
		if err := r.d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			ref, err = events.Save(ctx, tx, r.a.ID, notifydelivery.EventType, payload)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		r.w.Settle(t)
		var attempts int
		var failed bool
		var lastErr *string
		if err := r.d.Admin.QueryRow(context.Background(),
			`SELECT attempts, failed_at IS NOT NULL, last_error FROM events WHERE uuid = $1::uuid`, ref.UUID).Scan(&attempts, &failed, &lastErr); err != nil {
			t.Fatal(err)
		}
		if attempts != 1 || !failed || lastErr == nil || !strings.Contains(*lastErr, "notifydelivery") {
			t.Errorf("%s: attempts=%d failed=%v last_error=%v", name, attempts, failed, lastErr)
		}
	}
}
