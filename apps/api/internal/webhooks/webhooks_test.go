package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

type world struct {
	d    *testutil.DB
	svc  *Service
	a, b testutil.Tenant
}

func newWorld(t *testing.T) *world {
	t.Helper()
	d := testutil.NewDB(t)
	ring, err := secretbox.NewKeyring(map[string][]byte{"k1": []byte("k1-master-key-for-tests-32bytes!")}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	w := &world{d: d, a: d.SeedTenant(t, "Shop A", "a.test", "active"), b: d.SeedTenant(t, "Shop B", "b.test", "active")}
	w.svc = &Service{Pool: d.App, Keys: ring, Tenants: tenancy.PGStore{Pool: d.App},
		CheckURL: func(string) error { return nil }}
	return w
}

func (w *world) ctx(tn testutil.Tenant) context.Context {
	return db.WithTenantID(context.Background(), tn.ID)
}

func (w *world) endpoint(t *testing.T, tn testutil.Tenant) Endpoint {
	t.Helper()
	ep, _, err := w.svc.Create(w.ctx(tn), Actor{}, CreateInput{URL: "https://hooks.example.com/" + tn.Domain})
	if err != nil {
		t.Fatal(err)
	}
	return ep
}

func (w *world) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := w.d.Admin.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func notice(tn testutil.Tenant, p events.FailedPayload) events.Event {
	raw, _ := json.Marshal(p)
	return events.Event{UUID: uuid.NewString(), TenantID: tn.ID, Type: events.FailedEventType, Version: 1, Payload: raw}
}

func visibleFailure(tn testutil.Tenant) events.FailedPayload {
	return events.FailedPayload{EventID: uuid.NewString(), EventType: "payment.capture", TenantID: tn.UUID, Reason: events.ReasonRetriesExhausted,
		Attempts: 10, FirstFailedAt: "2026-12-08T10:00:00Z", FailedAt: "2026-12-08T13:00:00Z", TenantVisible: true}
}

func TestFanOutQueuesOnceForTheOwnTenantsActiveEndpoints(t *testing.T) {
	w := newWorld(t)
	a1, a2, b1 := w.endpoint(t, w.a), w.endpoint(t, w.a), w.endpoint(t, w.b)
	off := "disabled"
	if _, err := w.svc.Update(w.ctx(w.a), Actor{}, a2.UUID, UpdateInput{Status: &off}); err != nil {
		t.Fatal(err)
	}
	ev := notice(w.a, visibleFailure(w.a))
	for i := 0; i < 3; i++ { // at least once delivery: the same notice can arrive again
		if err := w.svc.fanOutFailed(w.ctx(w.a), ev); err != nil {
			t.Fatalf("run %d: %v", i, err)
		}
	}
	if n := w.count(t, `SELECT count(*) FROM webhook_deliveries`); n != 1 {
		t.Fatalf("deliveries = %d, want 1 (one active endpoint of the tenant, queued once)", n)
	}
	if n := w.count(t, `SELECT count(*) FROM webhook_deliveries d JOIN webhook_endpoints e ON e.id = d.endpoint_id WHERE e.uuid = $1::uuid AND d.tenant_id = $2`, a1.UUID, w.a.ID); n != 1 {
		t.Fatal("the delivery is not for the active endpoint of tenant A")
	}
	if n := w.count(t, `SELECT count(*) FROM webhook_deliveries d JOIN webhook_endpoints e ON e.id = d.endpoint_id WHERE e.uuid = ANY($1::uuid[])`, []string{a2.UUID, b1.UUID}); n != 0 {
		t.Fatalf("%d deliveries for a disabled endpoint or another tenant's endpoint", n)
	}
	if n := w.count(t, `SELECT count(*) FROM events WHERE event_type = 'webhook.send'`); n != 1 {
		t.Fatalf("webhook.send events = %d, want 1", n)
	}
	// The delivery carries the id of the notice, so every try and every re-send has the same event id.
	if n := w.count(t, `SELECT count(*) FROM webhook_deliveries WHERE event_uuid = $1::uuid`, ev.UUID); n != 1 {
		t.Fatal("event id of the delivery is not the id of the notice")
	}
}

func TestFanOutDropsWhatTheTenantMustNotSee(t *testing.T) {
	w := newWorld(t)
	w.endpoint(t, w.a)

	infra := visibleFailure(w.a)
	infra.TenantVisible = false
	loop := visibleFailure(w.a)
	loop.EventType = SendEventType
	for name, p := range map[string]events.FailedPayload{"platform only failure": infra, "failure of a webhook delivery": loop} {
		if err := w.svc.fanOutFailed(w.ctx(w.a), notice(w.a, p)); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	if n := w.count(t, `SELECT count(*) FROM webhook_deliveries`); n != 0 {
		t.Fatalf("%d deliveries were made for platform only or webhook failures", n)
	}

	// A notice that names the other tenant is refused for good, not delivered and not retried.
	err := w.svc.fanOutFailed(w.ctx(w.a), notice(w.a, visibleFailure(w.b)))
	var perm interface{ Unwrap() error }
	if err == nil || !errors.As(err, &perm) {
		t.Fatalf("a notice naming another tenant: %v, want a permanent error", err)
	}
	if err := w.svc.fanOutFailed(w.ctx(w.a), events.Event{TenantID: w.a.ID, Payload: []byte(`not json`)}); err == nil {
		t.Fatal("an unreadable notice was accepted")
	}
	if n := w.count(t, `SELECT count(*) FROM webhook_deliveries`); n != 0 {
		t.Fatalf("%d deliveries after refused notices", n)
	}
}

func TestSendRechecksTheStoredAddress(t *testing.T) {
	w := newWorld(t)
	ep, _, err := w.svc.Create(w.ctx(w.a), Actor{}, CreateInput{URL: "http://127.0.0.1:9/in"}) // relaxed rule lets it in
	if err != nil {
		t.Fatal(err)
	}
	if err := w.svc.fanOutFailed(w.ctx(w.a), notice(w.a, visibleFailure(w.a))); err != nil {
		t.Fatal(err)
	}
	w.svc.CheckURL = nil // the real rule, as in production
	var id string
	if err := w.d.Admin.QueryRow(context.Background(), `SELECT uuid::text FROM webhook_deliveries`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(sendJob{DeliveryID: id})
	if err := w.svc.send(w.ctx(w.a), events.Event{TenantID: w.a.ID, Type: SendEventType, Payload: payload}); err != nil {
		t.Fatalf("send: %v (a blocked address ends the delivery, it does not retry)", err)
	}
	var status, code string
	var attempts int
	if err := w.d.Admin.QueryRow(context.Background(), `SELECT status, last_error, attempts FROM webhook_deliveries`).Scan(&status, &code, &attempts); err != nil {
		t.Fatal(err)
	}
	if status != "failed" || code != errBlockedURL || attempts != 0 {
		t.Fatalf("delivery = %s %s attempts %d, want failed blocked_url 0", status, code, attempts)
	}
	_ = ep
}

func TestSendSkipsAnEndpointThatIsOffOrGone(t *testing.T) {
	w := newWorld(t)
	for _, how := range []string{"disabled", "deleted"} {
		ep := w.endpoint(t, w.a)
		if err := w.svc.fanOutFailed(w.ctx(w.a), notice(w.a, visibleFailure(w.a))); err != nil {
			t.Fatal(err)
		}
		if how == "disabled" {
			off := "disabled"
			if _, err := w.svc.Update(w.ctx(w.a), Actor{}, ep.UUID, UpdateInput{Status: &off}); err != nil {
				t.Fatal(err)
			}
		} else if err := w.svc.Delete(w.ctx(w.a), Actor{}, ep.UUID); err != nil {
			t.Fatal(err)
		}
		var id string
		if err := w.d.Admin.QueryRow(context.Background(), `SELECT d.uuid::text FROM webhook_deliveries d JOIN webhook_endpoints e ON e.id = d.endpoint_id WHERE e.uuid = $1::uuid`, ep.UUID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		payload, _ := json.Marshal(sendJob{DeliveryID: id})
		if err := w.svc.send(w.ctx(w.a), events.Event{TenantID: w.a.ID, Payload: payload}); err != nil {
			t.Fatalf("%s: %v", how, err)
		}
		var code string
		if err := w.d.Admin.QueryRow(context.Background(), `SELECT last_error FROM webhook_deliveries WHERE uuid = $1::uuid`, id).Scan(&code); err != nil || code != errEndpointInactive {
			t.Fatalf("%s: last_error = %q (%v)", how, code, err)
		}
	}
}

func TestEndpointValidation(t *testing.T) {
	w := newWorld(t)
	real := *w.svc
	real.CheckURL = nil
	ctx := w.ctx(w.a)
	for name, in := range map[string]CreateInput{
		"http":                  {URL: "http://hooks.example.com/in"},
		"private":               {URL: "https://10.0.0.1/in"},
		"query":                 {URL: "https://hooks.example.com/in?token=x"},
		"unknown type":          {URL: "https://hooks.example.com/in", EventTypes: []string{"payment.capture"}},
		"test not subscribable": {URL: "https://hooks.example.com/in", EventTypes: []string{EventTest}},
		"long description":      {URL: "https://hooks.example.com/in", Description: "x"},
	} {
		if name == "long description" {
			in.Description = string(repeat('d', 201))
		}
		if _, _, err := real.Create(ctx, Actor{}, in); !errors.Is(err, ErrBadInput) {
			t.Errorf("%s: %v, want ErrBadInput", name, err)
		}
	}
	if n := w.count(t, `SELECT count(*) FROM webhook_endpoints`); n != 0 {
		t.Fatalf("bad input stored %d endpoints", n)
	}
	if _, _, err := real.Create(ctx, Actor{}, CreateInput{URL: "https://hooks.example.com/in", EventTypes: []string{EventFailed, EventFailed}}); err != nil {
		t.Fatal(err)
	}
	// The cap on endpoints per tenant.
	for i := 1; i < maxEndpoints; i++ {
		w.endpoint(t, w.a)
	}
	if _, _, err := w.svc.Create(ctx, Actor{}, CreateInput{URL: "https://hooks.example.com/one-more"}); !errors.Is(err, ErrBadInput) {
		t.Fatalf("endpoint %d: %v", maxEndpoints+1, err)
	}
	// Without a master key there is no endpoint, and a clear error.
	nokeys := *w.svc
	nokeys.Keys = nil
	if _, _, err := nokeys.Create(w.ctx(w.b), Actor{}, CreateInput{URL: "https://hooks.example.com/in"}); !errors.Is(err, ErrNoKeys) {
		t.Fatalf("no keys: %v", err)
	}
}

func repeat(r rune, n int) []rune {
	out := make([]rune, n)
	for i := range out {
		out[i] = r
	}
	return out
}

// A second worker may settle a try between this worker's read of the delivery and its own write. The try number
// must come from the counter the update returns, or the two collide on UNIQUE (delivery_id, attempt_no).
func TestSendNumbersTheTryFromTheCounterNotFromTheRowItRead(t *testing.T) {
	w := newWorld(t)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		// Another worker finishes its own try of the same delivery while this request is in flight.
		_, err := w.d.Admin.Exec(context.Background(), `WITH d AS (
			UPDATE webhook_deliveries SET attempts = attempts + 1 RETURNING id, tenant_id, attempts)
			INSERT INTO webhook_delivery_attempts (tenant_id, delivery_id, attempt_no, started_at, duration_ms, status_code)
			SELECT tenant_id, id, attempts, now(), 1, 500 FROM d`)
		if err != nil {
			t.Error(err)
		}
		rw.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()
	w.svc.Client = srv.Client()
	if _, _, err := w.svc.Create(w.ctx(w.a), Actor{}, CreateInput{URL: srv.URL + "/in"}); err != nil {
		t.Fatal(err)
	}
	if err := w.svc.fanOutFailed(w.ctx(w.a), notice(w.a, visibleFailure(w.a))); err != nil {
		t.Fatal(err)
	}
	var id string
	if err := w.d.Admin.QueryRow(context.Background(), `SELECT uuid::text FROM webhook_deliveries`).Scan(&id); err != nil {
		t.Fatal(err)
	}
	payload, _ := json.Marshal(sendJob{DeliveryID: id})
	err := w.svc.send(w.ctx(w.a), events.Event{TenantID: w.a.ID, Type: SendEventType, Payload: payload})
	if err == nil || strings.Contains(err.Error(), "record attempt") {
		t.Fatalf("send = %v, want the plain 500 failure and no clash on the try number", err)
	}
	var tries, last, attempts int
	if err := w.d.Admin.QueryRow(context.Background(), `SELECT count(*), max(attempt_no), (SELECT attempts FROM webhook_deliveries) FROM webhook_delivery_attempts`).
		Scan(&tries, &last, &attempts); err != nil {
		t.Fatal(err)
	}
	if tries != 2 || last != 2 || attempts != 2 {
		t.Fatalf("tries %d, last try number %d, counter %d; want 2, 2, 2", tries, last, attempts)
	}
}

// Each fraud event type has its own body. A type the module does not know is an error and never falls through to
// the body of another type.
func TestFraudFanOutHasNoDefaultBody(t *testing.T) {
	s := &Service{}
	for _, c := range []struct{ typ, payload string }{
		{"fraud.flag.unknown", `{"flag_uuid":"` + uuid.NewString() + `"}`},
		{"", `{"flag_uuid":"` + uuid.NewString() + `"}`},
	} {
		err := s.fanOutFraud(c.typ)(context.Background(), events.Event{TenantID: 1, Payload: json.RawMessage(c.payload)})
		if err == nil {
			t.Errorf("type %q was accepted", c.typ)
		}
	}
	// An empty body is refused for both known types.
	for _, typ := range []string{EventFraudRaised, EventFraudResolved} {
		if err := s.fanOutFraud(typ)(context.Background(), events.Event{TenantID: 1, Payload: json.RawMessage(`{}`)}); err == nil {
			t.Errorf("%s: an empty body was accepted", typ)
		}
	}
}
