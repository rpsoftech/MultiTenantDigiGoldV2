package otpdelivery_test

import (
	"context"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/eventstest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify/sendlimit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/otpdelivery"
)

func (r *rig) limit(max int) {
	l := &sendlimit.Limiter{Client: r.w.Redis, Prefix: r.w.Prefix, Max: max,
		PerKind: map[string]int{notify.KindOTPLogin: max}}
	// The world's consumer already has the code handlers without a limit: take a fresh one.
	old := r.w.Consumer
	r.w.Consumer = &events.Consumer{DB: old.DB, Queue: old.Queue, Log: old.Log, MaxAttempts: old.MaxAttempts,
		Backoff: old.Backoff, RecoverAfter: old.RecoverAfter, Lease: old.Lease}
	otpdelivery.Register(r.w.Consumer, r.rec, r.w.Store, r.d.App, eventstest.Quiet, otpdelivery.WithLimits(l))
}

func (r *rig) audits(t *testing.T, tenantID int64, action string) (n int) {
	t.Helper()
	if err := r.d.Admin.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND action = $2`,
		tenantID, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestLoginCodesOverTheLimitAreNotSent(t *testing.T) {
	r := newRig(t)
	r.limit(1)
	_, first := r.queue(t, r.a, notify.PurposeLogin, "9876543210", "111111")
	r.w.Bus.Publish(context.Background(), first)
	r.w.Settle(t)
	for _, code := range []string{"222222", "333333"} {
		c, ref := r.queue(t, r.a, notify.PurposeLogin, "9876543210", code)
		r.w.Bus.Publish(context.Background(), ref)
		r.w.Settle(t)
		if failed, processed := r.state(t, ref); failed || !processed {
			t.Fatalf("event failed=%v processed=%v", failed, processed)
		}
		if _, found, _ := r.w.Store.Get(context.Background(), c.ID); found {
			t.Fatal("a refused code is still held")
		}
	}
	if n := r.rec.CodeCount(notify.PurposeLogin); n != 1 {
		t.Fatalf("%d codes sent for a limit of 1", n)
	}
	if n := r.audits(t, r.a.ID, "customer_otp_send_failed"); n != 2 {
		t.Fatalf("send failures audited %d times", n)
	}
	if n := r.audits(t, r.a.ID, "notification_limit_reached"); n != 1 {
		t.Fatalf("limit audited %d times, want once per hour", n)
	}
	// Another tenant still gets its code.
	_, ref := r.queue(t, r.b, notify.PurposeLogin, "9876543211", "444444")
	r.w.Bus.Publish(context.Background(), ref)
	r.w.Settle(t)
	if n := r.rec.CodeCount(notify.PurposeLogin); n != 2 {
		t.Fatalf("tenant B got no code: %d sent", n)
	}
}

func TestTransactionCodesAreSentOverTheLimit(t *testing.T) {
	r := newRig(t)
	r.limit(1)
	for _, p := range []notify.Purpose{notify.PurposeCounterCredit, notify.PurposeWithdrawal} {
		for _, code := range []string{"111111", "222222"} {
			_, ref := r.queue(t, r.a, p, "9876543210", code)
			r.w.Bus.Publish(context.Background(), ref)
		}
		r.w.Settle(t)
		if n := r.rec.CodeCount(p); n != 2 {
			t.Fatalf("%s: %d codes sent", p, n)
		}
	}
	if n := r.audits(t, r.a.ID, "notification_limit_reached"); n != 2 {
		t.Fatalf("limit audited %d times, want once per kind", n)
	}
}

func TestTheCodeAlertIsRecordedByTheRetryWhenTheAuditWriteFails(t *testing.T) {
	r := newRig(t)
	r.limit(1)
	// The first write of the limit audit row fails: the sequence counts it even though the insert is rolled back.
	if _, err := r.d.Admin.Exec(context.Background(), `
		CREATE SEQUENCE limit_audit_tries;
		GRANT USAGE ON SEQUENCE limit_audit_tries TO PUBLIC;
		CREATE FUNCTION fail_first_limit_audit() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF NEW.action = 'notification_limit_reached' AND nextval('limit_audit_tries') = 1 THEN
				RAISE EXCEPTION 'audit is down';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER fail_first_limit_audit BEFORE INSERT ON audit_logs FOR EACH ROW EXECUTE FUNCTION fail_first_limit_audit();`); err != nil {
		t.Fatal(err)
	}
	for _, code := range []string{"111111", "222222"} {
		_, ref := r.queue(t, r.a, notify.PurposeWithdrawal, "9876543210", code)
		r.w.Bus.Publish(context.Background(), ref)
		r.w.Settle(t)
	}
	if n := r.rec.CodeCount(notify.PurposeWithdrawal); n != 2 {
		t.Fatalf("%d codes sent", n)
	}
	if n := r.audits(t, r.a.ID, "notification_limit_reached"); n != 1 {
		t.Fatalf("audit rows %d after a failed write", n)
	}
}
