package flowtest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/webhooks"
)

const (
	canaryPayload = "canary-original-payload-98765"
	hooksPath     = "/v1/admin/webhooks"
	delivPath     = "/v1/admin/webhook-deliveries"
)

// received is one request a receiver got.
type received struct {
	Header http.Header
	Body   []byte
}

// receiver is a local webhook receiver. status decides the answer from the number of the request (1 for the first).
type receiver struct {
	srv    *httptest.Server
	mu     sync.Mutex
	got    []received
	status func(n int) int
	// answerBody is sent back with every answer: it must never reach the delivery log.
	answerBody string
}

func newReceiver(t *testing.T) *receiver {
	t.Helper()
	r := &receiver{status: func(int) int { return 200 }, answerBody: "receiver-says-secret-reply-24680"}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		r.mu.Lock()
		r.got = append(r.got, received{req.Header.Clone(), b})
		n := len(r.got)
		st := r.status(n)
		r.mu.Unlock()
		w.WriteHeader(st)
		_, _ = w.Write([]byte(r.answerBody))
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *receiver) requests() []received {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]received(nil), r.got...)
}

func (r *receiver) url() string { return r.srv.URL + "/hook" }

func addEndpoint(t *testing.T, e *Env, owner Session, url string, types ...string) (uuid, secret string) {
	t.Helper()
	body := map[string]any{"url": url}
	if len(types) > 0 {
		body["event_types"] = types
	}
	r := e.Call(t, owner, "POST", hooksPath, "", body)
	if r.Status != 201 {
		t.Fatalf("create endpoint: %d %v", r.Status, r.Body)
	}
	return r.Str("uuid"), r.Str("secret")
}

// testHandlers makes event types that always fail, once per Env.
var failingTypes = struct{ visible, platform string }{"test.charge", "test.infra"}

func (e *Env) registerFailingTypes(t *testing.T) {
	t.Helper()
	fail := func(context.Context, events.Event) error { return context.DeadlineExceeded }
	e.Events.Consumer.Handle(failingTypes.visible, events.Handler{Run: fail, Policy: events.Policy{MaxAttempts: 2, TenantVisible: true}})
	e.Events.Consumer.Handle(failingTypes.platform, events.Handler{Run: fail, Policy: events.Policy{MaxAttempts: 2}})
}

// failEvent saves an event of the type in the tenant and publishes it. The settled result is a locked event and its notice.
func (e *Env) failEvent(t *testing.T, tn testutil.Tenant, eventType string) {
	t.Helper()
	ctx := e.Ctx(tn)
	var ref events.Ref
	err := e.DB.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		ref, err = events.Save(ctx, tx, tn.ID, eventType, map[string]string{"note": canaryPayload})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Events.Bus.Publish(ctx, ref); err != nil {
		t.Fatal(err)
	}
	e.Events.Settle(t)
}

func (e *Env) deliveries(t *testing.T, tn testutil.Tenant) []map[string]any {
	t.Helper()
	owner := e.Staff(t, tn, "reader-"+Key("r")+"@x.test", "owner")
	r := e.Call(t, owner, "GET", delivPath, "", nil)
	if r.Status != 200 {
		t.Fatalf("list deliveries: %d %v", r.Status, r.Body)
	}
	items, _ := r.Body["items"].([]any)
	out := make([]map[string]any, 0, len(items))
	for _, it := range items {
		out = append(out, it.(map[string]any))
	}
	return out
}

func TestWebhookEndpointLifecycleOverHTTP(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	rcv := newReceiver(t)

	r := e.Call(t, owner, "POST", hooksPath, "", map[string]any{"url": rcv.url(), "description": " ERP ", "event_types": []string{"event.failed", "event.failed"}})
	if r.Status != 201 || r.Str("description") != "ERP" || r.Str("status") != "active" || r.Int("secret_version") != 1 {
		t.Fatalf("create: %d %v", r.Status, r.Body)
	}
	id, secret1 := r.Str("uuid"), r.Str("secret")
	if !strings.HasPrefix(secret1, "whsec_") || r.Str("secret_hint") != "****"+secret1[len(secret1)-4:] {
		t.Fatalf("secret %q hint %q", secret1, r.Str("secret_hint"))
	}
	for _, k := range []string{"id", "tenant_id", "key_id", "ciphertext", "wrapped_dek"} {
		if _, has := r.Body[k]; has {
			t.Fatalf("create answer has field %q", k)
		}
	}

	// The secret is not in the list, ever.
	l := e.Call(t, owner, "GET", hooksPath, "", nil)
	raw, _ := json.Marshal(l.Body)
	noSecrets(t, "list answer", string(raw), secret1, secret1[6:])
	if items, _ := l.Body["items"].([]any); l.Status != 200 || len(items) != 1 {
		t.Fatalf("list: %d %v", l.Status, l.Body)
	}
	if cat, _ := l.Body["event_types"].([]any); len(cat) != 11 {
		t.Fatalf("catalogue = %v", l.Body["event_types"])
	}

	// Update: types, description, status. The secret stays.
	p := e.Call(t, owner, "PATCH", hooksPath+"/"+id, "", map[string]any{"description": "billing", "status": "disabled"})
	if p.Status != 200 || p.Str("description") != "billing" || p.Str("status") != "disabled" || p.Int("secret_version") != 1 {
		t.Fatalf("patch: %d %v", p.Status, p.Body)
	}
	if _, has := p.Body["secret"]; has {
		t.Fatal("patch answer has the secret")
	}
	if p := e.Call(t, owner, "PATCH", hooksPath+"/"+id, "", map[string]any{"status": "deleted"}); p.Status != 400 {
		t.Fatalf("status deleted via patch = %d", p.Status)
	}
	e.Call(t, owner, "PATCH", hooksPath+"/"+id, "", map[string]any{"status": "active"})

	// Rotation: a new secret, once; the version goes up; the old secret signs nothing from now on.
	e.Clock.Advance(time.Hour)
	rot := e.Call(t, owner, "POST", hooksPath+"/"+id+"/rotate-secret", "", nil)
	secret2 := rot.Str("secret")
	if rot.Status != 200 || rot.Int("secret_version") != 2 || secret2 == "" || secret2 == secret1 {
		t.Fatalf("rotate: %d %v", rot.Status, rot.Body)
	}
	e.failEventWithTypes(t)
	reqs := rcv.requests()
	if len(reqs) != 1 {
		t.Fatalf("receiver got %d requests, want 1", len(reqs))
	}
	h := reqs[0].Header
	if err := webhooks.Verify(secret2, h.Get(webhooks.HeaderTimestamp), h.Get(webhooks.HeaderSignature), reqs[0].Body, e.Clock.Now(), time.Hour); err != nil {
		t.Fatalf("signature does not verify with the new secret: %v", err)
	}
	if err := webhooks.Verify(secret1, h.Get(webhooks.HeaderTimestamp), h.Get(webhooks.HeaderSignature), reqs[0].Body, e.Clock.Now(), time.Hour); err == nil {
		t.Fatal("the rotated away secret still verifies")
	}

	// Delete: the secret is wiped, the endpoint leaves the list, the log stays.
	if d := e.Call(t, owner, "DELETE", hooksPath+"/"+id, "", nil); d.Status != 204 {
		t.Fatalf("delete: %d", d.Status)
	}
	if n := e.Count(t, `SELECT count(*) FROM webhook_endpoints WHERE uuid = $1::uuid AND status = 'deleted' AND ciphertext IS NULL AND wrapped_dek IS NULL AND key_id IS NULL`, id); n != 1 {
		t.Fatal("the deleted endpoint still holds a sealed secret")
	}
	if l := e.Call(t, owner, "GET", hooksPath, "", nil); len(l.Body["items"].([]any)) != 0 {
		t.Fatal("deleted endpoint is still listed")
	}
	for _, c := range [][2]string{{"DELETE", ""}, {"PATCH", ""}, {"POST", "/rotate-secret"}, {"POST", "/test"}} {
		if r := e.Call(t, owner, c[0], hooksPath+"/"+id+c[1], "", map[string]any{"status": "active"}); r.Status != 404 {
			t.Errorf("%s %s on a deleted endpoint = %d, want 404", c[0], c[1], r.Status)
		}
	}
	if n := e.Count(t, `SELECT count(*) FROM webhook_deliveries`); n != 1 {
		t.Fatalf("the delivery log lost rows: %d", n)
	}
}

// failEventWithTypes fails one tenant visible event of tenant A.
func (e *Env) failEventWithTypes(t *testing.T) {
	t.Helper()
	e.registerFailingTypes(t)
	e.failEvent(t, e.A, failingTypes.visible)
}

func TestWebhookEndpointInputRolesAndSecrets(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	counterStaff := e.Staff(t, e.A, "counter@a.test", "counter_staff")
	cust := e.Customer(t, e.A, "9000000001")
	e.Webhooks.CheckURL = nil // the real address rule
	defer func() { e.Webhooks.CheckURL = func(string) error { return nil } }()

	for name, body := range map[string]map[string]any{
		"http":         {"url": "http://hooks.example.com/in"},
		"localhost":    {"url": "https://localhost/in"},
		"metadata ip":  {"url": "https://169.254.169.254/latest"},
		"query":        {"url": "https://hooks.example.com/in?token=s3cret"},
		"unknown type": {"url": "https://hooks.example.com/in", "event_types": []string{"payment.capture"}},
		"no url":       {},
	} {
		r := e.Call(t, owner, "POST", hooksPath, "", body)
		if r.Status != 400 {
			t.Errorf("%s: %d %v", name, r.Status, r.Body)
		}
		raw, _ := json.Marshal(r.Body)
		noSecrets(t, name+" answer", string(raw), "s3cret")
	}
	if e.Count(t, `SELECT count(*) FROM webhook_endpoints`) != 0 {
		t.Fatal("bad input stored an endpoint")
	}
	body := map[string]any{"url": "https://hooks.example.com/in"}
	for name, s := range map[string]Session{"counter staff": counterStaff, "customer": cust} {
		for _, c := range [][2]string{{"GET", hooksPath}, {"POST", hooksPath}, {"GET", delivPath},
			{"PATCH", hooksPath + "/0190f0d6-0000-7000-8000-000000000000"}, {"POST", delivPath + "/0190f0d6-0000-7000-8000-000000000000/resend"}} {
			if r := e.Call(t, s, c[0], c[1], "", body); r.Status != 403 {
				t.Errorf("%s %s %s = %d, want 403", name, c[0], c[1], r.Status)
			}
		}
	}
	if r := e.CallTenant(t, e.A, "", "GET", hooksPath, "", nil); r.Status != 401 {
		t.Fatalf("anonymous = %d", r.Status)
	}
	if r := e.Call(t, owner, "PATCH", hooksPath+"/nope", "", body); r.Status != 404 {
		t.Fatalf("bad uuid = %d", r.Status)
	}
}

func TestFailureNoticeReachesOnlyTheOwnTenantsWebhookSigned(t *testing.T) {
	e := New(t)
	ownerA := e.Staff(t, e.A, "owner@a.test", "owner")
	ownerB := e.Staff(t, e.B, "owner@b.test", "owner")
	rcvA, rcvB := newReceiver(t), newReceiver(t)
	epA, secretA := addEndpoint(t, e, ownerA, rcvA.url())
	_, secretB := addEndpoint(t, e, ownerB, rcvB.url())
	e.registerFailingTypes(t)

	// A platform only failure of tenant A reaches nobody. A tenant visible one reaches tenant A only.
	e.failEvent(t, e.A, failingTypes.platform)
	if len(rcvA.requests()) != 0 || len(rcvB.requests()) != 0 {
		t.Fatal("a platform only failure was sent to a tenant")
	}
	e.failEvent(t, e.A, failingTypes.visible)

	if got := len(rcvB.requests()); got != 0 {
		t.Fatalf("tenant B's webhook got %d requests for tenant A's failure", got)
	}
	reqs := rcvA.requests()
	if len(reqs) != 1 {
		t.Fatalf("tenant A's webhook got %d requests, want 1", len(reqs))
	}
	req := reqs[0]
	h := req.Header
	if err := webhooks.Verify(secretA, h.Get(webhooks.HeaderTimestamp), h.Get(webhooks.HeaderSignature), req.Body, e.Clock.Now(), webhooks.ReplayWindow); err != nil {
		t.Fatalf("signature: %v", err)
	}
	if err := webhooks.Verify(secretB, h.Get(webhooks.HeaderTimestamp), h.Get(webhooks.HeaderSignature), req.Body, e.Clock.Now(), webhooks.ReplayWindow); err == nil {
		t.Fatal("the signature verifies with another tenant's secret")
	}
	if h.Get(webhooks.HeaderEvent) != "event.failed" || h.Get("Content-Type") != "application/json" {
		t.Fatalf("headers %v", h)
	}

	// The body is the envelope and the safe summary, nothing else.
	var env struct {
		ID        string         `json:"id"`
		Type      string         `json:"type"`
		CreatedAt string         `json:"created_at"`
		TenantID  string         `json:"tenant_id"`
		Data      map[string]any `json:"data"`
	}
	if err := json.Unmarshal(req.Body, &env); err != nil {
		t.Fatal(err)
	}
	if env.ID != h.Get(webhooks.HeaderID) || env.Type != "event.failed" || env.TenantID != e.A.UUID || env.CreatedAt == "" {
		t.Fatalf("envelope %+v vs headers %v", env, h)
	}
	wantKeys := map[string]bool{"event_id": true, "event_type": true, "tenant_id": true, "reason": true, "attempts": true,
		"first_failed_at": true, "failed_at": true, "tenant_visible": true}
	for k := range env.Data {
		if !wantKeys[k] {
			t.Errorf("summary has an unexpected field %q", k)
		}
	}
	if env.Data["event_type"] != failingTypes.visible || env.Data["reason"] != "retries_exhausted" || env.Data["tenant_id"] != e.A.UUID || env.Data["attempts"].(float64) != 2 {
		t.Fatalf("summary %v", env.Data)
	}
	noSecrets(t, "delivery body", string(req.Body), canaryPayload, "last_error", secretA, secretB)

	// The log shows one delivered delivery, with the code of the answer and no body.
	items := e.deliveries(t, e.A)
	if len(items) != 1 || items[0]["status"] != "delivered" || items[0]["endpoint_uuid"] != epA || items[0]["last_status_code"].(float64) != 200 || items[0]["attempts"].(float64) != 1 {
		t.Fatalf("log %v", items)
	}
	if got := e.deliveries(t, e.B); len(got) != 0 {
		t.Fatalf("tenant B's log has %d rows", len(got))
	}
	raw, _ := json.Marshal(items)
	noSecrets(t, "delivery log", string(raw), rcvA.answerBody, canaryPayload)
}

func TestDeliveryRetriesThenLocksThenResendsWithTheSameEventId(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	rcv := newReceiver(t)
	rcv.status = func(int) int { return 503 }
	addEndpoint(t, e, owner, rcv.url())
	e.registerFailingTypes(t)
	e.failEvent(t, e.A, failingTypes.visible)

	// The default policy is 8 tries. The receiver saw them all, each signed afresh, all with the same event id.
	reqs := rcv.requests()
	if len(reqs) != 8 {
		t.Fatalf("receiver got %d requests, want 8", len(reqs))
	}
	for _, r := range reqs {
		if r.Header.Get(webhooks.HeaderID) != reqs[0].Header.Get(webhooks.HeaderID) {
			t.Fatal("the event id changed between tries")
		}
	}
	items := e.deliveries(t, e.A)
	if len(items) != 1 || items[0]["status"] != "failed" || items[0]["attempts"].(float64) != 8 || items[0]["last_status_code"].(float64) != 503 || items[0]["last_error"] != "retries_exhausted" {
		t.Fatalf("log %v", items)
	}
	id := items[0]["uuid"].(string)
	d := e.Call(t, owner, "GET", delivPath+"/"+id, "", nil)
	if log, _ := d.Body["attempt_log"].([]any); d.Status != 200 || len(log) != 8 || log[0].(map[string]any)["status_code"].(float64) != 503 || log[0].(map[string]any)["attempt"].(float64) != 8 {
		t.Fatalf("detail: %d %v", d.Status, d.Body)
	}
	raw, _ := json.Marshal(d.Body)
	noSecrets(t, "detail", string(raw), rcv.answerBody)

	// The webhook.send event is locked, and its notice says tenant_visible false: no webhook about a webhook.
	if n := e.Count(t, `SELECT count(*) FROM events WHERE event_type = 'webhook.send' AND failed_at IS NOT NULL`); n != 1 {
		t.Fatalf("locked webhook.send events = %d", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM events WHERE event_type = 'event.failed' AND payload->>'event_type' = 'webhook.send' AND (payload->>'tenant_visible')::boolean = false`); n != 1 {
		t.Fatalf("platform notices about the delivery = %d, want 1", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM webhook_deliveries`); n != 1 || e.Events.Open(t) != 0 {
		t.Fatalf("a loop: %d deliveries, %d open events", n, e.Events.Open(t))
	}

	// Pending deliveries cannot be re-sent. A locked one can, and the receiver sees the same event id again.
	rcv.mu.Lock()
	rcv.status = func(int) int { return 200 }
	rcv.mu.Unlock()
	if r := e.Call(t, owner, "POST", delivPath+"/"+id+"/resend", "", nil); r.Status != 202 {
		t.Fatalf("resend: %d %v", r.Status, r.Body)
	}
	e.Events.Settle(t)
	reqs = rcv.requests()
	if len(reqs) != 9 || reqs[8].Header.Get(webhooks.HeaderID) != reqs[0].Header.Get(webhooks.HeaderID) {
		t.Fatalf("after the re-send: %d requests", len(reqs))
	}
	items = e.deliveries(t, e.A)
	if items[0]["status"] != "delivered" || items[0]["attempts"].(float64) != 9 || items[0]["resends"].(float64) != 1 {
		t.Fatalf("log after resend %v", items)
	}
	// A delivered delivery can be sent again by hand too; an unknown one is a 404.
	if r := e.Call(t, owner, "POST", delivPath+"/"+id+"/resend", "", nil); r.Status != 202 {
		t.Fatalf("second resend: %d", r.Status)
	}
	e.Events.Settle(t)
	if r := e.Call(t, owner, "POST", delivPath+"/0190f0d6-0000-7000-8000-000000000000/resend", "", nil); r.Status != 404 {
		t.Fatalf("unknown delivery: %d", r.Status)
	}
}

func TestDeliveryRecoversAfterFailures(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	rcv := newReceiver(t)
	rcv.status = func(n int) int {
		if n < 3 {
			return 500
		}
		return 204
	}
	addEndpoint(t, e, owner, rcv.url())
	e.registerFailingTypes(t)
	e.failEvent(t, e.A, failingTypes.visible)
	items := e.deliveries(t, e.A)
	if len(items) != 1 || items[0]["status"] != "delivered" || items[0]["attempts"].(float64) != 3 || items[0]["last_status_code"].(float64) != 204 {
		t.Fatalf("log %v", items)
	}
	if e.Count(t, `SELECT count(*) FROM events WHERE failed_at IS NOT NULL AND event_type = 'webhook.send'`) != 0 {
		t.Fatal("a delivery that recovered was locked")
	}
}

func TestDeliveryDoesNotFollowRedirectsOrLeakAnswers(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	target := newReceiver(t)
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.url(), http.StatusFound)
	}))
	defer redir.Close()
	addEndpoint(t, e, owner, redir.URL+"/hook")
	e.registerFailingTypes(t)
	e.failEvent(t, e.A, failingTypes.visible)
	if len(target.requests()) != 0 {
		t.Fatal("a redirect was followed")
	}
	items := e.deliveries(t, e.A)
	if len(items) != 1 || items[0]["status"] != "failed" || items[0]["last_status_code"].(float64) != 302 {
		t.Fatalf("log %v", items)
	}
}

func TestTestDeliveryAndDisabledEndpoint(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	rcv := newReceiver(t)
	id, secret := addEndpoint(t, e, owner, rcv.url())
	r := e.Call(t, owner, "POST", hooksPath+"/"+id+"/test", "", nil)
	if r.Status != 202 || r.Str("delivery_uuid") == "" {
		t.Fatalf("test: %d %v", r.Status, r.Body)
	}
	e.Events.Settle(t)
	reqs := rcv.requests()
	if len(reqs) != 1 || reqs[0].Header.Get(webhooks.HeaderEvent) != "webhook.test" {
		t.Fatalf("receiver %v", reqs)
	}
	h := reqs[0].Header
	if err := webhooks.Verify(secret, h.Get(webhooks.HeaderTimestamp), h.Get(webhooks.HeaderSignature), reqs[0].Body, e.Clock.Now(), webhooks.ReplayWindow); err != nil {
		t.Fatal(err)
	}
	// A test send is a staff action on the endpoint: the audit trail names the person and the endpoint.
	if n := e.Count(t, `SELECT count(*) FROM audit_logs a JOIN webhook_endpoints w ON w.id = a.entity_id
		WHERE a.action = 'webhook_endpoint.test' AND a.entity = 'webhook_endpoint' AND a.actor_type = 'staff' AND a.actor_id IS NOT NULL AND w.uuid = $1`, id); n != 1 {
		t.Fatalf("audit rows for the test send = %d, want 1", n)
	}
	e.Call(t, owner, "PATCH", hooksPath+"/"+id, "", map[string]any{"status": "disabled"})
	if r := e.Call(t, owner, "POST", hooksPath+"/"+id+"/test", "", nil); r.Status != 400 {
		t.Fatalf("test on a disabled endpoint = %d", r.Status)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'webhook_endpoint.test'`); n != 1 {
		t.Fatalf("a refused test send left an audit row: %d", n)
	}
	e.registerFailingTypes(t)
	e.failEvent(t, e.A, failingTypes.visible)
	if len(rcv.requests()) != 1 || len(e.deliveries(t, e.A)) != 1 {
		t.Fatal("a disabled endpoint got a delivery")
	}
}

func TestNoticeNamingAnotherTenantIsRefused(t *testing.T) {
	e := New(t)
	ownerA := e.Staff(t, e.A, "owner@a.test", "owner")
	ownerB := e.Staff(t, e.B, "owner@b.test", "owner")
	rcvA, rcvB := newReceiver(t), newReceiver(t)
	addEndpoint(t, e, ownerA, rcvA.url())
	addEndpoint(t, e, ownerB, rcvB.url())
	// A notice saved in tenant A that names tenant B must not be routed anywhere.
	ctx := e.Ctx(e.A)
	var ref events.Ref
	err := e.DB.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		ref, err = events.SaveV(ctx, tx, e.A.ID, events.FailedEventType, 1, events.FailedPayload{EventID: "0190f0d6-0000-7000-8000-000000000001",
			EventType: "payment.capture", TenantID: e.B.UUID, Reason: "permanent", Attempts: 1, FirstFailedAt: "2026-12-08T10:00:00Z",
			FailedAt: "2026-12-08T10:00:00Z", TenantVisible: true})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = e.Events.Bus.Publish(ctx, ref)
	e.Events.Settle(t)
	if len(rcvA.requests())+len(rcvB.requests()) != 0 || e.Count(t, `SELECT count(*) FROM webhook_deliveries`) != 0 {
		t.Fatal("a notice naming another tenant was delivered")
	}
	if e.Count(t, `SELECT count(*) FROM events WHERE event_type = 'event.failed' AND failure_reason = 'permanent' AND failed_at IS NOT NULL`) != 1 {
		t.Fatal("the mismatched notice was not locked as permanent")
	}
}

func TestIntegrationRoutesNeedScopesAndStayInTheTenant(t *testing.T) {
	e := New(t)
	ownerA := e.Staff(t, e.A, "owner@a.test", "owner")
	ownerB := e.Staff(t, e.B, "owner@b.test", "owner")
	rcvA, rcvB := newReceiver(t), newReceiver(t)
	rcvA.status = func(int) int { return 500 }
	addEndpoint(t, e, ownerA, rcvA.url())
	addEndpoint(t, e, ownerB, rcvB.url())
	e.registerFailingTypes(t)
	e.failEvent(t, e.A, failingTypes.visible)
	e.failEvent(t, e.B, failingTypes.visible)
	idA := e.deliveries(t, e.A)[0]["uuid"].(string)
	idB := e.deliveries(t, e.B)[0]["uuid"].(string)

	_, readA := makeKey(t, e, ownerA, "reader", "webhooks:read")
	_, writeA := makeKey(t, e, ownerA, "writer", "webhooks:write")
	_, bothB := makeKey(t, e, ownerB, "both", "webhooks:read", "webhooks:write")
	call := func(tn testutil.Tenant, key, method, path string) Resp {
		return e.CallTenant(t, tn, key, method, "/integration/v1"+path, "", nil)
	}

	// Scopes: read lists but cannot re-send; write re-sends but cannot list.
	if r := call(e.A, readA, "GET", "/webhook-deliveries"); r.Status != 200 || len(r.Body["items"].([]any)) != 1 {
		t.Fatalf("read key list: %d %v", r.Status, r.Body)
	}
	if r := call(e.A, readA, "POST", "/webhook-deliveries/"+idA+"/resend"); r.Status != 403 || r.ErrCode() != "insufficient_scope" {
		t.Fatalf("read key resend: %d %v", r.Status, r.Body)
	}
	if r := call(e.A, writeA, "GET", "/webhook-deliveries"); r.Status != 403 || r.ErrCode() != "insufficient_scope" {
		t.Fatalf("write key list: %d %v", r.Status, r.Body)
	}
	if r := call(e.A, "", "GET", "/webhook-deliveries"); r.Status != 401 {
		t.Fatalf("no key: %d", r.Status)
	}
	// Tenant isolation: tenant A's key sees none of B's log and cannot re-send B's delivery; B's key likewise.
	if r := call(e.B, writeA, "POST", "/webhook-deliveries/"+idB+"/resend"); r.Status != 404 {
		t.Fatalf("A's key re-sending B's delivery: %d %v", r.Status, r.Body)
	}
	rb := call(e.A, bothB, "GET", "/webhook-deliveries")
	if items := rb.Body["items"].([]any); len(items) != 1 || items[0].(map[string]any)["uuid"] != idB {
		t.Fatalf("B's key sees %v", rb.Body)
	}
	if r := call(e.A, bothB, "POST", "/webhook-deliveries/"+idA+"/resend"); r.Status != 404 {
		t.Fatalf("B's key re-sending A's delivery: %d", r.Status)
	}
	// A key with write scope re-sends its own delivery; the audit trail names the key, not a person.
	before := len(rcvA.requests())
	if r := call(e.A, writeA, "POST", "/webhook-deliveries/"+idA+"/resend"); r.Status != 202 {
		t.Fatalf("write key resend: %d %v", r.Status, r.Body)
	}
	e.Events.Settle(t)
	if len(rcvA.requests()) <= before {
		t.Fatal("the re-send did not reach the receiver")
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'webhook_delivery.resend' AND actor_type = 'api_key' AND actor_id IS NULL AND detail ? 'api_key'`); n != 1 {
		t.Fatalf("audit rows naming the key = %d", n)
	}
	// The row names the delivery it acted on, not 0.
	if n := e.Count(t, `SELECT count(*) FROM audit_logs a JOIN webhook_deliveries d ON d.id = a.entity_id
		WHERE a.action = 'webhook_delivery.resend' AND a.entity = 'webhook_delivery' AND d.uuid = $1`, idA); n != 1 {
		t.Fatalf("audit rows pointing at the delivery = %d, want 1", n)
	}
	// Filters on the list.
	if r := call(e.A, readA, "GET", "/webhook-deliveries?status=nonsense"); r.Status != 400 {
		t.Fatalf("bad status filter: %d", r.Status)
	}
	if r := call(e.A, readA, "GET", "/webhook-deliveries?endpoint=nope"); r.Status != 400 {
		t.Fatalf("bad endpoint filter: %d", r.Status)
	}
}

func TestWebhookSecretsNeverLeak(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	rcv := newReceiver(t)
	rcv.status = func(n int) int {
		if n == 1 {
			return 500
		}
		return 200
	}
	id, s1 := addEndpoint(t, e, owner, rcv.url())
	rot := e.Call(t, owner, "POST", hooksPath+"/"+id+"/rotate-secret", "", nil)
	s2 := rot.Str("secret")
	e.registerFailingTypes(t)
	e.failEvent(t, e.A, failingTypes.visible)
	e.Call(t, owner, "POST", hooksPath+"/"+id+"/test", "", nil)
	e.Events.Settle(t)
	e.Call(t, owner, "DELETE", hooksPath+"/"+id, "", nil)

	// Secrets are registered with the harness: its final check reads every event row for them too.
	e.tokens = append(e.tokens, s1, s2)
	secrets := []string{s1, s2, s1[6:], s2[6:]}
	for _, table := range []string{"webhook_endpoints", "webhook_deliveries", "webhook_delivery_attempts", "audit_logs", "changelog.entries", "events"} {
		var dump string
		if err := e.DB.Admin.QueryRow(context.Background(), `SELECT coalesce(string_agg(t::text, ' '), '') FROM `+table+` t`).Scan(&dump); err != nil {
			t.Fatal(err)
		}
		noSecrets(t, table, dump, secrets...)
		noSecrets(t, table, dump, rcv.answerBody)
	}
	noSecrets(t, "log", e.ConfigLog.String(), secrets...)
	noSecrets(t, "log", e.ConfigLog.String(), rcv.answerBody)
	// The change log keeps the history of the endpoint and none of the sealed bytes.
	if e.Count(t, `SELECT count(*) FROM changelog.entries WHERE table_name = 'webhook_endpoints'`) < 3 {
		t.Fatal("the endpoint history is not in the change log")
	}
	if e.Count(t, `SELECT count(*) FROM changelog.entries WHERE table_name = 'webhook_endpoints' AND (data ? 'ciphertext' OR data ? 'wrapped_dek' OR data ? 'key_id')`) != 0 {
		t.Fatal("sealed columns are in the change log")
	}
}
