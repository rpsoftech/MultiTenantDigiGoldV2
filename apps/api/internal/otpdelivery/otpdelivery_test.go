package otpdelivery_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/eventstest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/otpdelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

type rig struct {
	d    *testutil.DB
	w    *eventstest.World
	rec  *notify.Recorder
	a, b testutil.Tenant
}

func newRig(t *testing.T) *rig {
	t.Helper()
	d := testutil.NewDB(t)
	rec := &notify.Recorder{}
	r := &rig{d: d, rec: rec, a: d.SeedTenant(t, "Shop A", "a.test", "active"), b: d.SeedTenant(t, "Shop B", "b.test", "active")}
	r.w = eventstest.New(t, d.App, d.Admin, rec)
	return r
}

// queue does what a request does: hold the code, save the event in a transaction, publish after the commit.
func (r *rig) queue(t *testing.T, tn testutil.Tenant, p notify.Purpose, phone, code string) (otpdelivery.Challenge, events.Ref) {
	t.Helper()
	ctx := db.WithTenantID(context.Background(), tn.ID)
	c := otpdelivery.Challenge{ID: otpdelivery.NewID(), Phone: phone, Code: code, Purpose: p}
	if err := r.w.Dispatcher.Hold(ctx, c, 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	var ref events.Ref
	err := r.d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		ref, err = r.w.Dispatcher.Enqueue(ctx, tx, tn.ID, p, c.ID)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return c, ref
}

func (r *rig) payload(t *testing.T, ref events.Ref) string {
	t.Helper()
	var raw []byte
	if err := r.d.Admin.QueryRow(context.Background(), `SELECT payload::text FROM events WHERE uuid = $1::uuid`, ref.UUID).Scan(&raw); err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func TestCodeIsHeldInRedisAndTheEventCarriesOnlyTheChallengeID(t *testing.T) {
	r := newRig(t)
	c, ref := r.queue(t, r.a, notify.PurposeLogin, "9876543210", "482913")

	var p map[string]any
	if err := json.Unmarshal([]byte(r.payload(t, ref)), &p); err != nil {
		t.Fatal(err)
	}
	if len(p) != 1 || p["challenge_id"] != c.ID {
		t.Fatalf("payload = %v, want only challenge_id %s", p, c.ID)
	}
	for _, secret := range []string{"482913", "9876543210"} {
		if strings.Contains(r.payload(t, ref), secret) {
			t.Fatalf("payload leaks %q", secret)
		}
	}
	// The code waits in Redis under a short expiry.
	ttl, err := r.w.Redis.TTL(context.Background(), r.w.Prefix+"otp:challenge:"+c.ID).Result()
	if err != nil || ttl <= 0 || ttl > 5*time.Minute {
		t.Fatalf("ttl = %v (%v)", ttl, err)
	}
	// Nothing was sent inside the request.
	if r.rec.CodeCount(notify.PurposeLogin) != 0 {
		t.Fatal("a code was sent before the consumer ran")
	}
}

func TestConsumerSendsTheCodeAndDeletesIt(t *testing.T) {
	r := newRig(t)
	c, ref := r.queue(t, r.a, notify.PurposeCounterCredit, "9876543210", "482913")
	r.w.Bus.Publish(context.Background(), ref)
	r.w.Settle(t)

	got, ok := r.rec.LastCode()
	if !ok || got.Phone != "9876543210" || got.OTP != "482913" || got.Purpose != notify.PurposeCounterCredit {
		t.Fatalf("sent %+v %v", got, ok)
	}
	if _, found, _ := r.w.Store.Get(context.Background(), c.ID); found {
		t.Fatal("the code is still in Redis after delivery")
	}
}

func TestEveryPurposeUsesItsOwnEventType(t *testing.T) {
	r := newRig(t)
	for p, want := range map[notify.Purpose]string{
		notify.PurposeLogin: "otp.login", notify.PurposeCounterCredit: "otp.counter_credit", notify.PurposeWithdrawal: "otp.withdrawal",
	} {
		_, ref := r.queue(t, r.a, p, "9876543210", "111222")
		var typ string
		if err := r.d.Admin.QueryRow(context.Background(), `SELECT event_type FROM events WHERE uuid = $1::uuid`, ref.UUID).Scan(&typ); err != nil || typ != want {
			t.Fatalf("%s: type %q (%v)", p, typ, err)
		}
	}
	if _, err := otpdelivery.EventType("mystery"); err == nil {
		t.Fatal("unknown purpose accepted")
	}
}

func TestDuplicateDeliveryMessagesTheCustomerOnce(t *testing.T) {
	r := newRig(t)
	_, ref := r.queue(t, r.a, notify.PurposeLogin, "9876543210", "482913")
	for i := 0; i < 3; i++ {
		r.w.Bus.Publish(context.Background(), ref)
	}
	r.w.Settle(t)
	if n := r.rec.CodeCount(notify.PurposeLogin); n != 1 {
		t.Fatalf("customer got %d messages", n)
	}
	// The event is replayed after it was processed (a consumer that died before its bookkeeping): the code is gone,
	// so nothing goes out again.
	if _, err := r.d.Admin.Exec(context.Background(), `UPDATE events SET processed_at = NULL, attempts = 0 WHERE uuid = $1::uuid`, ref.UUID); err != nil {
		t.Fatal(err)
	}
	r.w.Bus.Publish(context.Background(), ref)
	r.w.Settle(t)
	if n := r.rec.CodeCount(notify.PurposeLogin); n != 1 {
		t.Fatalf("a replayed event sent the code again: %d messages", n)
	}
}

func TestExpiredCodeIsDroppedWithoutSending(t *testing.T) {
	r := newRig(t)
	c, ref := r.queue(t, r.a, notify.PurposeLogin, "9876543210", "482913")
	if err := r.w.Store.Delete(context.Background(), c.ID); err != nil { // Redis expired it before the consumer came
		t.Fatal(err)
	}
	r.w.Bus.Publish(context.Background(), ref)
	r.w.Settle(t)
	if r.rec.CodeCount(notify.PurposeLogin) != 0 {
		t.Fatal("sent a code that no longer exists")
	}
	if _, p := r.state(t, ref); !p {
		t.Fatal("the event should be processed: there is nothing left to deliver")
	}
}

func (r *rig) state(t *testing.T, ref events.Ref) (failed, processed bool) {
	t.Helper()
	var f, p *time.Time
	if err := r.d.Admin.QueryRow(context.Background(), `SELECT failed_at, processed_at FROM events WHERE uuid = $1::uuid`, ref.UUID).Scan(&f, &p); err != nil {
		t.Fatal(err)
	}
	return f != nil, p != nil
}

func TestSenderFailureRetriesThenSucceeds(t *testing.T) {
	r := newRig(t)
	r.rec.FailOTP = errors.New("provider down")
	_, ref := r.queue(t, r.a, notify.PurposeLogin, "9876543210", "482913")
	r.w.Bus.Publish(context.Background(), ref)
	// First try fails and is scheduled again; the provider comes back before the attempts run out.
	if _, err := r.w.Consumer.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if r.rec.CodeCount(notify.PurposeLogin) != 0 {
		t.Fatal("sent despite the failing provider")
	}
	r.rec.FailOTP = nil
	r.w.Settle(t)
	if got, ok := r.rec.LastCode(); !ok || got.OTP != "482913" {
		t.Fatalf("after recovery sent %+v %v", got, ok)
	}
	var attempts int
	if err := r.d.Admin.QueryRow(context.Background(), `SELECT attempts FROM events WHERE uuid = $1::uuid`, ref.UUID).Scan(&attempts); err != nil || attempts < 2 {
		t.Fatalf("attempts = %d (%v)", attempts, err)
	}
}

func TestFailedDeliveryDropsTheCodeAndAudits(t *testing.T) {
	r := newRig(t)
	r.rec.FailOTP = errors.New("provider down")
	c, ref := r.queue(t, r.a, notify.PurposeWithdrawal, "9876543210", "482913")
	r.w.Bus.Publish(context.Background(), ref)
	r.w.Settle(t)
	if failed, _ := r.state(t, ref); !failed {
		t.Fatal("event not failed after the attempts")
	}
	if _, found, _ := r.w.Store.Get(context.Background(), c.ID); found {
		t.Fatal("an undeliverable code stays in Redis")
	}
	var n int
	if err := r.d.Admin.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND action = 'withdrawal_code_send_failed' AND actor_type = 'system'`, r.a.ID).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit rows = %d (%v)", n, err)
	}
}

func TestHoldFailsWhenRedisIsGone(t *testing.T) {
	r := newRig(t)
	_ = r.w.Redis.Close()
	err := r.w.Dispatcher.Hold(context.Background(), otpdelivery.Challenge{ID: otpdelivery.NewID(), Phone: "9876543210", Code: "1", Purpose: notify.PurposeLogin}, time.Minute)
	if !errors.Is(err, otpdelivery.ErrHold) {
		t.Fatalf("got %v", err)
	}
	if err := r.w.Dispatcher.Hold(context.Background(), otpdelivery.Challenge{ID: "not-a-uuid"}, time.Minute); err == nil {
		t.Fatal("a challenge id that is not a uuid was accepted")
	}
}

// The payload is an external contract (docs/events.md, version 1): only the challenge id.
func TestOTPPayloadShapeIsVersion1(t *testing.T) {
	b, err := json.Marshal(otpdelivery.Payload{ChallengeID: "0f8fad5b-d9cb-469f-a165-70867728950e"})
	if err != nil || string(b) != `{"challenge_id":"0f8fad5b-d9cb-469f-a165-70867728950e"}` {
		t.Fatalf("%s %v", b, err)
	}
}

// A payload no retry can fix is failed on the first try, not retried until the limit.
func TestBadOTPPayloadFailsAtOnce(t *testing.T) {
	r := newRig(t)
	ctx := db.WithTenantID(context.Background(), r.a.ID)
	for name, payload := range map[string]map[string]any{
		"bad challenge id": {"challenge_id": "nope"},
		"wrong type":       {"challenge_id": 7},
	} {
		var ref events.Ref
		if err := r.d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			ref, err = events.Save(ctx, tx, r.a.ID, "otp.login", payload)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		r.w.Settle(t)
		var attempts int
		var failed bool
		if err := r.d.Admin.QueryRow(context.Background(),
			`SELECT attempts, failed_at IS NOT NULL FROM events WHERE uuid = $1::uuid`, ref.UUID).Scan(&attempts, &failed); err != nil {
			t.Fatal(err)
		}
		if attempts != 1 || !failed {
			t.Errorf("%s: attempts=%d failed=%v", name, attempts, failed)
		}
	}
}
