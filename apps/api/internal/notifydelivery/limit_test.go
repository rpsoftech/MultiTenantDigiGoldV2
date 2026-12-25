package notifydelivery_test

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify/sendlimit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notifydelivery"
)

func (r *rig) handleLimited(max int, log *bytes.Buffer, providers ...notify.Provider) {
	notifydelivery.Register(r.w.Consumer, &notifydelivery.Handler{DB: r.d.App, Providers: providers,
		Log: slog.New(slog.NewTextHandler(log, nil)), Limits: &sendlimit.Limiter{Client: r.w.Redis, Prefix: r.w.Prefix, Max: max}})
}

func (r *rig) audits(t *testing.T, tenantID int64, action string) (n int) {
	t.Helper()
	if err := r.d.Admin.QueryRow(context.Background(), `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND action = $2`,
		tenantID, action).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestAMessageOverTheLimitIsFailedOnItsRowAndAlerted(t *testing.T) {
	r := newRig(t)
	var log bytes.Buffer
	r.handleLimited(1, &log, r.wa)
	r.send(t, r.a, sipFailed(r.custA))
	r.w.Settle(t)
	over := r.send(t, r.a, sipFailed(r.custA))
	r.send(t, r.a, sipFailed(r.custA))
	r.w.Settle(t)

	if n := r.wa.count(); n != 1 {
		t.Fatalf("%d messages left for a limit of 1", n)
	}
	if p, f := r.eventState(t, over); !p || f {
		t.Fatalf("event processed=%v failed=%v: a refused message is not retried", p, f)
	}
	var failed int
	if err := r.d.Admin.QueryRow(context.Background(),
		`SELECT count(*) FROM notifications WHERE tenant_id = $1 AND status = 'failed' AND last_error = 'send limit reached'`,
		r.a.ID).Scan(&failed); err != nil || failed != 2 {
		t.Fatalf("failed rows %d (%v)", failed, err)
	}
	if n := r.audits(t, r.a.ID, "notification_limit_reached"); n != 1 {
		t.Fatalf("audit rows %d, want one per hour", n)
	}
	if n := strings.Count(log.String(), "ALERT notification send limit reached"); n != 1 {
		t.Fatalf("%d alerts:\n%s", n, log.String())
	}

	// Another tenant is not affected.
	r.send(t, r.b, sipFailed(r.custB))
	r.w.Settle(t)
	if r.wa.count() != 2 || r.audits(t, r.b.ID, "notification_limit_reached") != 0 {
		t.Fatalf("tenant B was held by tenant A's limit: %d sends", r.wa.count())
	}
}

func TestMessagesCarryTheShopAsSender(t *testing.T) {
	r := newRig(t)
	r.handle(r.wa)
	r.send(t, r.b, sipFailed(r.custB))
	r.w.Settle(t)
	if r.wa.count() != 1 || r.wa.calls[0].FromName != "Shop B" {
		t.Fatalf("calls %+v", r.wa.calls)
	}
}

func TestTheAlertIsRecordedByTheRetryWhenTheAuditWriteFails(t *testing.T) {
	r := newRig(t)
	var log bytes.Buffer
	r.handleLimited(1, &log, r.wa)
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
	r.send(t, r.a, sipFailed(r.custA))
	r.w.Settle(t)
	over := r.send(t, r.a, sipFailed(r.custA))
	r.w.Settle(t)
	if p, f := r.eventState(t, over); !p || f {
		t.Fatalf("event processed=%v failed=%v", p, f)
	}
	if n := r.audits(t, r.a.ID, "notification_limit_reached"); n != 1 {
		t.Fatalf("audit rows %d after a failed write", n)
	}
}
