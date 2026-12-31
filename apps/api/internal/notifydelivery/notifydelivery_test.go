package notifydelivery_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/eventstest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify/whatsappgateway"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notifydelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// fake is a provider with a script: each call takes the next error from errs (nil means success).
type fake struct {
	name string
	ch   notify.Channel

	mu    sync.Mutex
	errs  []error
	every error // returned by every call once errs is used up
	calls []notify.Message
	noID  bool // succeed but return an empty provider message id
}

func (f *fake) Name() string            { return f.name }
func (f *fake) Channel() notify.Channel { return f.ch }

func (f *fake) Send(_ context.Context, m notify.Message) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, m)
	if len(f.errs) > 0 {
		e := f.errs[0]
		f.errs = f.errs[1:]
		if e != nil {
			return "", e
		}
	} else if f.every != nil {
		return "", f.every
	}
	if f.noID {
		return "", nil
	}
	return fmt.Sprintf("%s-msg-%d", f.name, len(f.calls)), nil
}

func (f *fake) count() int { f.mu.Lock(); defer f.mu.Unlock(); return len(f.calls) }

// ParseStatus accepts a callback whose X-Sig header is "ok" and whose body is a JSON list of {id, status}.
func (f *fake) ParseStatus(h http.Header, body []byte) ([]notify.StatusUpdate, error) {
	if h.Get("X-Sig") != "ok" {
		return nil, notify.ErrBadSignature
	}
	var in []struct{ ID, Status string }
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, notify.ErrBadCallback
	}
	var out []notify.StatusUpdate
	for _, i := range in {
		out = append(out, notify.StatusUpdate{ProviderMessageID: i.ID, Status: notify.Status(i.Status), At: time.Now()})
	}
	return out, nil
}

type rig struct {
	d      *testutil.DB
	w      *eventstest.World
	wa     *fake
	mail   *fake
	a, b   testutil.Tenant
	custA  string // public uuid of a customer of tenant A
	custB  string
	notify *notifydelivery.Notifier
}

func newRig(t *testing.T) *rig {
	t.Helper()
	d := testutil.NewDB(t)
	r := &rig{d: d, wa: &fake{name: "fake_wa", ch: notify.ChannelWhatsApp}, mail: &fake{name: "fake_mail", ch: notify.ChannelEmail}}
	r.a = d.SeedTenant(t, "Shop A", "a.test", "active")
	r.b = d.SeedTenant(t, "Shop B", "b.test", "active")
	r.custA = r.customer(t, r.a, "9876500001", "")
	r.custB = r.customer(t, r.b, "9876500002", "")
	// LogSender is not a provider, so the world registers no notification handler: the test registers its own.
	r.w = eventstest.New(t, d.App, d.Admin, notify.LogSender{Log: eventstest.Quiet})
	r.notify = r.w.Notifier
	return r
}

func (r *rig) handle(providers ...notify.Provider) {
	notifydelivery.Register(r.w.Consumer, &notifydelivery.Handler{DB: r.d.App, Providers: providers, Log: eventstest.Quiet})
}

func (r *rig) customer(t *testing.T, tn testutil.Tenant, phone, email string) string {
	t.Helper()
	id := r.d.SeedCustomer(t, tn.ID, phone)
	if email != "" {
		if _, err := r.d.Admin.Exec(context.Background(), `UPDATE customers SET email = $2 WHERE id = $1`, id, email); err != nil {
			t.Fatal(err)
		}
	}
	var u string
	if err := r.d.Admin.QueryRow(context.Background(), `SELECT uuid::text FROM customers WHERE id = $1`, id).Scan(&u); err != nil {
		t.Fatal(err)
	}
	return u
}

// send does what a service does: save the event in a tenant transaction, publish after the commit.
func (r *rig) send(t *testing.T, tn testutil.Tenant, req notifydelivery.Request) events.Ref {
	t.Helper()
	ctx := db.WithTenantID(context.Background(), tn.ID)
	var ref events.Ref
	if err := r.d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		ref, err = r.notify.Enqueue(ctx, tx, tn.ID, req)
		return err
	}); err != nil {
		t.Fatalf("enqueue: %v", err)
	}
	r.notify.Publish(ctx, ref)
	return ref
}

func sipFailed(customer string) notifydelivery.Request {
	return notifydelivery.Request{Kind: notify.KindSIPFailed, CustomerUUID: customer, Params: map[string]string{
		"metal": "gold", "paid": "Rs 1,000.00", "date": "08 Dec 2026", "reason": "payment was declined"}}
}

type row struct {
	Channel, Provider, Status, Recipient string
	MessageID, LastError                 *string
	Attempts                             int
}

func (r *rig) rows(t *testing.T, tn testutil.Tenant) map[string]row {
	t.Helper()
	rs, err := r.d.Admin.Query(context.Background(),
		`SELECT channel, provider, status, recipient_masked, provider_message_id, last_error, attempts
		 FROM notifications WHERE tenant_id = $1 ORDER BY channel`, tn.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rs.Close()
	out := map[string]row{}
	for rs.Next() {
		var x row
		if err := rs.Scan(&x.Channel, &x.Provider, &x.Status, &x.Recipient, &x.MessageID, &x.LastError, &x.Attempts); err != nil {
			t.Fatal(err)
		}
		out[x.Channel] = x
	}
	return out
}

func (r *rig) eventState(t *testing.T, ref events.Ref) (processed, failed bool) {
	t.Helper()
	if err := r.d.Admin.QueryRow(context.Background(),
		`SELECT processed_at IS NOT NULL, failed_at IS NOT NULL FROM events WHERE uuid = $1::uuid`, ref.UUID).Scan(&processed, &failed); err != nil {
		t.Fatal(err)
	}
	return
}

func TestMessageGoesToEveryChannelTheCustomerHasAndRowsKeepProviderIdentity(t *testing.T) {
	r := newRig(t)
	r.handle(r.wa, r.mail)
	cust := r.customer(t, r.a, "9876500003", "Asha@Example.com")
	ref := r.send(t, r.a, sipFailed(cust))
	r.w.Settle(t)

	if p, f := r.eventState(t, ref); !p || f {
		t.Fatalf("event processed=%v failed=%v", p, f)
	}
	rows := r.rows(t, r.a)
	wa, em := rows["whatsapp"], rows["email"]
	if wa.Status != "sent" || wa.Provider != "fake_wa" || wa.MessageID == nil || *wa.MessageID != "fake_wa-msg-1" || wa.Attempts != 1 {
		t.Errorf("whatsapp row %+v", wa)
	}
	if em.Status != "sent" || em.Provider != "fake_mail" || em.MessageID == nil || *em.MessageID != "fake_mail-msg-1" {
		t.Errorf("email row %+v", em)
	}
	// Only a masked recipient is stored.
	if wa.Recipient != "******0003" || strings.Contains(em.Recipient, "sha") || !strings.HasSuffix(em.Recipient, "@Example.com") {
		t.Errorf("recipients %q %q", wa.Recipient, em.Recipient)
	}
	// The rows of the customer with no email in this tenant do not exist; the other tenant has none either.
	if n := len(r.rows(t, r.b)); n != 0 {
		t.Errorf("tenant B has %d rows", n)
	}

	m := r.wa.calls[0]
	if m.Template != "sip_failed" || m.To.Phone != "9876500003" || len(m.Params) != 5 || m.Params[0] != "Shop A" || m.Params[4] != "payment was declined" {
		t.Errorf("whatsapp message %+v", m)
	}
	if !strings.Contains(m.Text, "Shop A") || strings.Contains(m.Text, "{") {
		t.Errorf("text %q", m.Text)
	}
	if e := r.mail.calls[0]; e.To.Email != "Asha@Example.com" || !strings.Contains(e.Subject, "gold") {
		t.Errorf("email message %+v", e)
	}
	// The message id handed to the provider is the notification uuid: a stable idempotency key.
	var uid string
	_ = r.d.Admin.QueryRow(context.Background(), `SELECT uuid::text FROM notifications WHERE channel = 'whatsapp' AND tenant_id = $1`, r.a.ID).Scan(&uid)
	if m.ID != uid {
		t.Errorf("message id %q, row uuid %q", m.ID, uid)
	}
}

func TestProviderWithoutAMessageIDStoresNullAndDoesNotCollide(t *testing.T) {
	r := newRig(t)
	r.wa.noID = true
	r.handle(r.wa)
	// Two messages on the same provider that both come back with an empty id: the unique index on
	// (provider, provider_message_id) must not see two empty strings.
	r.send(t, r.a, sipFailed(r.custA))
	r.send(t, r.a, sipFailed(r.custA))
	r.w.Settle(t)
	var sent, nulls int
	if err := r.d.Admin.QueryRow(context.Background(),
		`SELECT count(*) FILTER (WHERE status = 'sent'), count(*) FILTER (WHERE provider_message_id IS NULL)
		 FROM notifications WHERE tenant_id = $1`, r.a.ID).Scan(&sent, &nulls); err != nil {
		t.Fatal(err)
	}
	if sent != 2 || nulls != 2 {
		t.Fatalf("sent %d, null ids %d, want 2 and 2", sent, nulls)
	}
}

func TestChannelWithoutAContactIsSkipped(t *testing.T) {
	r := newRig(t)
	r.handle(r.wa, r.mail)
	r.send(t, r.a, sipFailed(r.custA)) // no email on file
	r.w.Settle(t)
	if r.wa.count() != 1 || r.mail.count() != 0 {
		t.Fatalf("calls: whatsapp %d, email %d", r.wa.count(), r.mail.count())
	}
	if rows := r.rows(t, r.a); len(rows) != 1 || rows["whatsapp"].Status != "sent" {
		t.Fatalf("rows %+v", rows)
	}
}

func TestRedeliveredEventDoesNotSendAgain(t *testing.T) {
	r := newRig(t)
	r.handle(r.wa)
	ref := r.send(t, r.a, sipFailed(r.custA))
	r.w.Settle(t)
	if r.wa.count() != 1 {
		t.Fatalf("calls %d", r.wa.count())
	}
	// A consumer that died after its side effect and before it marked the event processed: open it again and
	// let the same event run a second time.
	if _, err := r.d.Admin.Exec(context.Background(),
		`UPDATE events SET processed_at = NULL, claimed_until = NULL, next_attempt_at = now() WHERE uuid = $1::uuid`, ref.UUID); err != nil {
		t.Fatal(err)
	}
	r.w.Settle(t)
	if r.wa.count() != 1 {
		t.Fatalf("redelivery sent again: %d calls", r.wa.count())
	}
	var n int
	_ = r.d.Admin.QueryRow(context.Background(), `SELECT count(*) FROM notifications`).Scan(&n)
	if n != 1 {
		t.Fatalf("%d rows for one event and channel", n)
	}
}

func TestRetryResendsOnlyTheChannelThatFailed(t *testing.T) {
	r := newRig(t)
	cust := r.customer(t, r.a, "9876500004", "m@example.com")
	r.wa.errs = []error{errors.New("gateway timeout"), errors.New("gateway timeout")}
	r.handle(r.wa, r.mail)
	ref := r.send(t, r.a, sipFailed(cust))
	r.w.Settle(t)

	if p, f := r.eventState(t, ref); !p || f {
		t.Fatalf("event processed=%v failed=%v", p, f)
	}
	if r.wa.count() != 3 || r.mail.count() != 1 {
		t.Fatalf("calls: whatsapp %d (want 3), email %d (want 1)", r.wa.count(), r.mail.count())
	}
	wa := r.rows(t, r.a)["whatsapp"]
	if wa.Status != "sent" || wa.Attempts != 3 || wa.LastError != nil {
		t.Fatalf("whatsapp row %+v", wa)
	}
	// Every try carried the same message id.
	if r.wa.calls[0].ID != r.wa.calls[2].ID {
		t.Error("message id changed between tries")
	}
}

func TestPermanentFailureIsNotRetriedAndDoesNotBlockOtherChannels(t *testing.T) {
	r := newRig(t)
	cust := r.customer(t, r.a, "9876500005", "m@example.com")
	r.wa.every = notify.Permanent(errors.New("number is not on whatsapp"))
	r.handle(r.wa, r.mail)
	ref := r.send(t, r.a, sipFailed(cust))
	r.w.Settle(t)

	if p, f := r.eventState(t, ref); !p || f {
		t.Fatalf("event processed=%v failed=%v", p, f)
	}
	if r.wa.count() != 1 {
		t.Fatalf("a permanent failure was retried: %d calls", r.wa.count())
	}
	rows := r.rows(t, r.a)
	if rows["whatsapp"].Status != "failed" || rows["whatsapp"].LastError == nil || rows["email"].Status != "sent" {
		t.Fatalf("rows %+v", rows)
	}
}

func TestRetriesUsedUpFailTheRowAndAuditIt(t *testing.T) {
	r := newRig(t)
	r.wa.every = errors.New("provider down")
	r.handle(r.wa)
	ref := r.send(t, r.a, sipFailed(r.custA))
	r.w.Settle(t)

	if p, f := r.eventState(t, ref); p || !f {
		t.Fatalf("event processed=%v failed=%v", p, f)
	}
	if r.wa.count() != 3 { // the world allows three tries
		t.Fatalf("calls %d", r.wa.count())
	}
	if row := r.rows(t, r.a)["whatsapp"]; row.Status != "failed" || row.MessageID != nil {
		t.Fatalf("row %+v", row)
	}
	var n int
	_ = r.d.Admin.QueryRow(context.Background(),
		`SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND action = 'notification_send_failed' AND actor_type = 'system'`, r.a.ID).Scan(&n)
	if n != 1 {
		t.Fatalf("%d audit rows", n)
	}
}

func TestNoProviderMeansNothingIsSentAndNothingFails(t *testing.T) {
	r := newRig(t)
	r.handle()
	ref := r.send(t, r.a, sipFailed(r.custA))
	r.w.Settle(t)
	if p, f := r.eventState(t, ref); !p || f {
		t.Fatalf("event processed=%v failed=%v", p, f)
	}
	if len(r.rows(t, r.a)) != 0 {
		t.Fatal("rows written without a provider")
	}
}

func TestCustomerOfAnotherTenantIsNeverMessaged(t *testing.T) {
	r := newRig(t)
	r.handle(r.wa)
	// Tenant A names a customer of tenant B.
	ref := r.send(t, r.a, sipFailed(r.custB))
	r.w.Settle(t)
	if p, f := r.eventState(t, ref); p || !f {
		t.Fatalf("event processed=%v failed=%v", p, f)
	}
	if r.wa.count() != 0 {
		t.Fatalf("a message was sent to another tenant's customer")
	}
	for _, tn := range []testutil.Tenant{r.a, r.b} {
		if n := len(r.rows(t, tn)); n != 0 {
			t.Errorf("tenant %d has %d rows", tn.ID, n)
		}
	}
}

func TestRowsAreInvisibleToOtherTenants(t *testing.T) {
	r := newRig(t)
	r.handle(r.wa)
	r.send(t, r.a, sipFailed(r.custA))
	r.send(t, r.b, sipFailed(r.custB))
	r.w.Settle(t)
	count := func(tn testutil.Tenant) (n int) {
		ctx := db.WithTenantID(context.Background(), tn.ID)
		err := r.d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM notifications`).Scan(&n)
		})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if count(r.a) != 1 || count(r.b) != 1 {
		t.Fatalf("tenant A sees %d, tenant B sees %d, want 1 each", count(r.a), count(r.b))
	}
	// Without a tenant nothing is visible.
	var n int
	if err := r.d.App.WithTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM notifications`).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("no tenant sees %d rows (err %v)", n, err)
	}
}

func TestTransactionBackedMessageReadsAmountsFromTheLedger(t *testing.T) {
	r := newRig(t)
	rec := &notify.Recorder{}
	r.handle(rec)
	cust := r.customer(t, r.a, "9876500006", "")
	var custID int64
	_ = r.d.Admin.QueryRow(context.Background(), `SELECT id FROM customers WHERE uuid = $1::uuid`, cust).Scan(&custID)

	ctx := db.WithTenantID(context.Background(), r.a.ID)
	post := func(typ string, qty int64, key string) string {
		var uuid string
		err := r.d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			p, err := ledger.Post(ctx, tx, ledger.Posting{
				CustomerID: custID, Metal: "gold", Type: typ, PaymentMode: "counter", QuantityMg: qty, ValuePaise: 1_200_000,
				PaidPaise: 1_150_000, DiscountPaise: 50_000, RatePaiseG: 600_000, IP: "10.0.0.1", IdempotencyKey: key, Now: time.Now().UTC()})
			uuid = p.TransactionUUID
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return uuid
	}
	buy := post(ledger.TypeBuyCounter, 2000, "k1")
	// A later movement must not change what the first receipt says: the balance is the one right after it.
	post(ledger.TypeBuyCounter, 1000, "k2")
	ref := r.send(t, r.a, notifydelivery.Request{Kind: notify.KindReceiptCounterCredit, Reference: buy})
	r.w.Settle(t)

	if p, f := r.eventState(t, ref); !p || f {
		t.Fatalf("event processed=%v failed=%v", p, f)
	}
	if len(rec.Receipts) != 1 {
		t.Fatalf("receipts %d", len(rec.Receipts))
	}
	got := rec.Receipts[0]
	if got.Kind != "counter_credit" || got.Reference != buy || got.QuantityMg != 2000 || got.BalanceMg != 2000 ||
		got.PaidPaise != 1_150_000 || got.DiscountPaise != 50_000 || got.ValuePaise != 1_200_000 || got.RatePaiseG != 600_000 || got.Metal != "gold" {
		t.Fatalf("receipt %+v", got)
	}
	// The event holds the kind and the transaction uuid and nothing else.
	var payload string
	_ = r.d.Admin.QueryRow(context.Background(), `SELECT payload::text FROM events WHERE uuid = $1::uuid`, ref.UUID).Scan(&payload)
	var m map[string]any
	_ = json.Unmarshal([]byte(payload), &m)
	if len(m) != 2 || m["kind"] != notify.KindReceiptCounterCredit || m["reference"] != buy {
		t.Fatalf("payload %s", payload)
	}
	if rec.Messages != nil {
		t.Fatal("a receipt was recorded as a plain message")
	}
}

func TestTransactionOfAnotherTenantIsNotFound(t *testing.T) {
	r := newRig(t)
	r.handle(r.wa)
	var custID int64
	_ = r.d.Admin.QueryRow(context.Background(), `SELECT id FROM customers WHERE uuid = $1::uuid`, r.custB).Scan(&custID)
	ctxB := db.WithTenantID(context.Background(), r.b.ID)
	var txn string
	if err := r.d.App.WithTenantTx(ctxB, func(ctx context.Context, tx pgx.Tx) error {
		p, err := ledger.Post(ctx, tx, ledger.Posting{CustomerID: custID, Metal: "gold", Type: ledger.TypeBuyCounter, PaymentMode: "counter",
			QuantityMg: 1000, ValuePaise: 600_000, PaidPaise: 600_000, RatePaiseG: 600_000, IP: "10.0.0.1", IdempotencyKey: "kb", Now: time.Now().UTC()})
		txn = p.TransactionUUID
		return err
	}); err != nil {
		t.Fatal(err)
	}
	ref := r.send(t, r.a, notifydelivery.Request{Kind: notify.KindReceiptCounterCredit, Reference: txn})
	r.w.Settle(t)
	if p, f := r.eventState(t, ref); p || !f || r.wa.count() != 0 {
		t.Fatalf("processed=%v failed=%v calls=%d", p, f, r.wa.count())
	}
}

func TestEnqueueRefusesWhatCannotBeSent(t *testing.T) {
	r := newRig(t)
	ctx := db.WithTenantID(context.Background(), r.a.ID)
	cases := map[string]notifydelivery.Request{
		"unknown kind":              {Kind: "marketing.blast", CustomerUUID: r.custA},
		"bad customer uuid":         {Kind: notify.KindSIPFailed, CustomerUUID: "1"},
		"receipt without a txn":     {Kind: notify.KindReceiptWithdrawal},
		"receipt with a bad txn id": {Kind: notify.KindReceiptWithdrawal, Reference: "nope"},
	}
	for name, req := range cases {
		err := r.d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			_, err := r.notify.Enqueue(ctx, tx, r.a.ID, req)
			return err
		})
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// A parameter named like a secret never gets into an event.
	bad := sipFailed(r.custA)
	bad.Params["otp"] = "123456"
	err := r.d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := r.notify.Enqueue(ctx, tx, r.a.ID, bad)
		return err
	})
	if !errors.Is(err, events.ErrSecretInPayload) {
		t.Errorf("secret param: %v", err)
	}
}

func TestEventsOfThisPackageHoldNoSecretsOrContacts(t *testing.T) {
	r := newRig(t)
	r.handle(r.wa)
	r.send(t, r.a, sipFailed(r.custA))
	r.w.Settle(t)
	eventstest.AssertNoSecrets(t, r.d.Admin, "9876500001")
}

// ---- delivery status ----

func (r *rig) sentWithID(t *testing.T, tn testutil.Tenant, cust string) string {
	t.Helper()
	r.send(t, tn, sipFailed(cust))
	r.w.Settle(t)
	row := r.rows(t, tn)["whatsapp"]
	if row.MessageID == nil {
		t.Fatalf("no message id: %+v", row)
	}
	return *row.MessageID
}

func (r *rig) ingestor() *notifydelivery.Ingestor {
	return &notifydelivery.Ingestor{DB: r.d.App, Registry: notify.NewRegistry(r.wa, r.mail), Log: eventstest.Quiet}
}

func cb(id, status string) []byte { return []byte(fmt.Sprintf(`[{"id":%q,"status":%q}]`, id, status)) }

func TestStatusCallbackMovesTheRowForwardOnly(t *testing.T) {
	r := newRig(t)
	r.handle(r.wa)
	id := r.sentWithID(t, r.a, r.custA)
	in := r.ingestor()
	h := http.Header{"X-Sig": {"ok"}}

	res, err := in.Apply(context.Background(), "fake_wa", h, cb(id, "delivered"))
	if err != nil || res.Applied != 1 {
		t.Fatalf("delivered: %+v %v", res, err)
	}
	if got := r.rows(t, r.a)["whatsapp"].Status; got != "delivered" {
		t.Fatalf("status %s", got)
	}
	// A late "sent" and a repeated "delivered" change nothing.
	for _, s := range []string{"sent", "delivered"} {
		res, err = in.Apply(context.Background(), "fake_wa", h, cb(id, s))
		if err != nil || res.Applied != 0 || res.Ignored != 1 {
			t.Fatalf("%s: %+v %v", s, res, err)
		}
	}
	if res, _ = in.Apply(context.Background(), "fake_wa", h, cb(id, "read")); res.Applied != 1 {
		t.Fatalf("read: %+v", res)
	}
	var delivered, read bool
	_ = r.d.Admin.QueryRow(context.Background(), `SELECT delivered_at IS NOT NULL, read_at IS NOT NULL FROM notifications WHERE tenant_id = $1`, r.a.ID).Scan(&delivered, &read)
	if !delivered || !read {
		t.Fatalf("timestamps delivered=%v read=%v", delivered, read)
	}
}

func TestStatusCallbackFailureKeepsTheReason(t *testing.T) {
	r := newRig(t)
	r.handle(r.wa)
	id := r.sentWithID(t, r.a, r.custA)
	body := []byte(fmt.Sprintf(`[{"id":%q,"status":"failed"}]`, id))
	if res, err := r.ingestor().Apply(context.Background(), "fake_wa", http.Header{"X-Sig": {"ok"}}, body); err != nil || res.Applied != 1 {
		t.Fatalf("%+v %v", res, err)
	}
	if row := r.rows(t, r.a)["whatsapp"]; row.Status != "failed" {
		t.Fatalf("row %+v", row)
	}
}

func TestStatusCallbackTouchesOnlyTheTenantThatOwnsTheMessage(t *testing.T) {
	r := newRig(t)
	r.handle(r.wa)
	idA := r.sentWithID(t, r.a, r.custA)
	idB := r.sentWithID(t, r.b, r.custB)
	if idA == idB {
		t.Fatal("ids collide")
	}
	if _, err := r.ingestor().Apply(context.Background(), "fake_wa", http.Header{"X-Sig": {"ok"}}, cb(idA, "delivered")); err != nil {
		t.Fatal(err)
	}
	if a, b := r.rows(t, r.a)["whatsapp"].Status, r.rows(t, r.b)["whatsapp"].Status; a != "delivered" || b != "sent" {
		t.Fatalf("tenant A %s, tenant B %s", a, b)
	}
}

func TestStatusCallbackRefusals(t *testing.T) {
	r := newRig(t)
	r.handle(r.wa)
	id := r.sentWithID(t, r.a, r.custA)
	in := r.ingestor()
	ctx := context.Background()

	if _, err := in.Apply(ctx, "fake_wa", http.Header{"X-Sig": {"forged"}}, cb(id, "delivered")); !errors.Is(err, notify.ErrBadSignature) {
		t.Errorf("forged: %v", err)
	}
	if got := r.rows(t, r.a)["whatsapp"].Status; got != "sent" {
		t.Errorf("forged callback changed the row to %s", got)
	}
	if _, err := in.Apply(ctx, "fake_wa", http.Header{"X-Sig": {"ok"}}, []byte(`nope`)); !errors.Is(err, notify.ErrBadCallback) {
		t.Errorf("garbage: %v", err)
	}
	if _, err := in.Apply(ctx, "ghost", nil, nil); !errors.Is(err, notify.ErrUnknownProvider) {
		t.Errorf("unknown provider: %v", err)
	}
	// A report for a message nobody knows, or with a status we do not know, is ignored.
	res, err := in.Apply(ctx, "fake_wa", http.Header{"X-Sig": {"ok"}}, []byte(fmt.Sprintf(`[{"id":"nope","status":"delivered"},{"id":%q,"status":"teleported"}]`, id)))
	if err != nil || res.Applied != 0 || res.Ignored != 2 {
		t.Errorf("unknown: %+v %v", res, err)
	}
	// The same provider message id under another provider name is not the same message.
	if _, err := in.Apply(ctx, "fake_mail", http.Header{"X-Sig": {"ok"}}, cb(id, "delivered")); err != nil {
		t.Fatal(err)
	}
	if got := r.rows(t, r.a)["whatsapp"].Status; got != "sent" {
		t.Errorf("another provider's callback changed the row to %s", got)
	}
}

func TestStatusWebhookRoute(t *testing.T) {
	r := newRig(t)
	r.handle(r.wa)
	id := r.sentWithID(t, r.a, r.custA)
	app := fiber.New()
	notifydelivery.Mount(app, r.ingestor())

	post := func(path, sig string, body []byte) (int, string) {
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
		req.Header.Set("X-Sig", sig)
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var b bytes.Buffer
		_, _ = b.ReadFrom(resp.Body)
		return resp.StatusCode, b.String()
	}
	if code, body := post("/webhooks/notifications/fake_wa", "ok", cb(id, "delivered")); code != 200 || !strings.Contains(body, `"applied":1`) {
		t.Errorf("ok: %d %s", code, body)
	}
	if code, _ := post("/webhooks/notifications/fake_wa", "bad", cb(id, "read")); code != 401 {
		t.Errorf("bad signature: %d", code)
	}
	if code, _ := post("/webhooks/notifications/fake_wa", "ok", []byte("x")); code != 400 {
		t.Errorf("garbage: %d", code)
	}
	if code, _ := post("/webhooks/notifications/ghost", "ok", cb(id, "read")); code != 404 {
		t.Errorf("unknown provider: %d", code)
	}
	if got := r.rows(t, r.a)["whatsapp"].Status; got != "delivered" {
		t.Errorf("status %s", got)
	}
}

// A gateway session that is logged out answers ErrProviderUnavailable. The message goes to the next provider of the
// channel in the same attempt, and the row names the provider that really carried it.
func TestMessageFailsOverToTheNextProviderWhenThePrimaryIsUnavailable(t *testing.T) {
	r := newRig(t)
	gw := &fake{name: "whatsapp_gateway", ch: notify.ChannelWhatsApp,
		every: fmt.Errorf("%w: whatsapp gateway session is not logged in", notify.ErrProviderUnavailable)}
	r.handle(gw, r.wa, r.mail)
	cust := r.customer(t, r.a, "9876500004", "asha@example.com")
	ref := r.send(t, r.a, sipFailed(cust))
	r.w.Settle(t)

	if p, f := r.eventState(t, ref); !p || f {
		t.Fatalf("event processed=%v failed=%v", p, f)
	}
	rows := r.rows(t, r.a)
	wa := rows["whatsapp"]
	if wa.Status != "sent" || wa.Provider != "fake_wa" || wa.MessageID == nil || *wa.MessageID != "fake_wa-msg-1" || wa.Attempts != 1 {
		t.Errorf("whatsapp row %+v", wa)
	}
	if rows["email"].Status != "sent" || len(rows) != 2 {
		t.Errorf("rows %+v", rows)
	}
	if gw.count() != 1 || r.wa.count() != 1 || r.mail.count() != 1 {
		t.Errorf("calls gateway %d fallback %d mail %d", gw.count(), r.wa.count(), r.mail.count())
	}
	// The fallback got the same message, with the same id.
	if r.wa.calls[0].ID != gw.calls[0].ID || r.wa.calls[0].Text != gw.calls[0].Text {
		t.Errorf("fallback message differs")
	}
}

func TestMessageIsRetriedLaterWhenEveryProviderIsUnavailableAndNotFailedAtOnce(t *testing.T) {
	r := newRig(t)
	down := fmt.Errorf("%w: logged out", notify.ErrProviderUnavailable)
	gw := &fake{name: "whatsapp_gateway", ch: notify.ChannelWhatsApp, errs: []error{down}}
	r.wa.errs = []error{down}
	r.handle(gw, r.wa)
	cust := r.customer(t, r.a, "9876500005", "")
	ref := r.send(t, r.a, sipFailed(cust))
	r.w.Settle(t)

	// The first try finds both down; the retry goes to the gateway again, which is back.
	if p, f := r.eventState(t, ref); !p || f {
		t.Fatalf("event processed=%v failed=%v", p, f)
	}
	wa := r.rows(t, r.a)["whatsapp"]
	if wa.Status != "sent" || wa.Provider != "whatsapp_gateway" || wa.Attempts != 2 {
		t.Errorf("row %+v", wa)
	}
}

func TestAPermanentFailureOnThePrimaryDoesNotFailOver(t *testing.T) {
	r := newRig(t)
	gw := &fake{name: "whatsapp_gateway", ch: notify.ChannelWhatsApp, every: notify.Permanent(errors.New("gateway did not send"))}
	r.handle(gw, r.wa)
	cust := r.customer(t, r.a, "9876500006", "")
	r.send(t, r.a, sipFailed(cust))
	r.w.Settle(t)

	wa := r.rows(t, r.a)["whatsapp"]
	if wa.Status != "failed" || wa.Provider != "whatsapp_gateway" || r.wa.count() != 0 {
		t.Errorf("row %+v fallback calls %d", wa, r.wa.count())
	}
}

// The real gateway provider against a fake gateway that answers 401: the message reaches the second provider, the
// row names it, and the token, the code and the full number stay out of the rows and the log.
func TestRealGatewayAnswering401FailsOverToTheSecondProvider(t *testing.T) {
	r := newRig(t)
	var hits atomic.Int64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(srv.Close)
	var logs bytes.Buffer
	const token = "integration-gateway-token"
	gw, err := whatsappgateway.New(whatsappgateway.Config{BaseURL: srv.URL, Token: token, Log: slog.New(slog.NewTextHandler(&logs, nil))})
	if err != nil {
		t.Fatal(err)
	}
	r.handle(gw, r.wa)
	cust := r.customer(t, r.a, "9876500007", "")
	ref := r.send(t, r.a, sipFailed(cust))
	r.w.Settle(t)
	// A second message while the session is down must not call the gateway again.
	r.send(t, r.a, sipFailed(r.customer(t, r.a, "9876500008", "")))
	r.w.Settle(t)

	if p, f := r.eventState(t, ref); !p || f {
		t.Fatalf("event processed=%v failed=%v", p, f)
	}
	if gw.Healthy() || hits.Load() != 1 || r.wa.count() != 2 {
		t.Errorf("healthy=%v gateway hits=%d fallback calls=%d", gw.Healthy(), hits.Load(), r.wa.count())
	}
	rows, err := r.d.Admin.Query(context.Background(),
		`SELECT provider, status, recipient_masked, coalesce(last_error, '') FROM notifications WHERE tenant_id = $1 AND channel = 'whatsapp'`, r.a.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var prov, status, masked, lastErr string
		if err := rows.Scan(&prov, &status, &masked, &lastErr); err != nil {
			t.Fatal(err)
		}
		n++
		if prov != "fake_wa" || status != "sent" || strings.Contains(masked+lastErr, "987650") {
			t.Errorf("row %s %s %q %q", prov, status, masked, lastErr)
		}
	}
	if n != 2 {
		t.Errorf("%d rows", n)
	}
	if strings.Contains(logs.String(), token) || !strings.Contains(logs.String(), "ALERT") {
		t.Errorf("log %q", logs.String())
	}
}

// After a failover the row names the provider that gave the last answer, for a failure as well as for a success.
func TestRowNamesTheFallbackProviderThatFailedAfterAFailover(t *testing.T) {
	down := fmt.Errorf("%w: logged out", notify.ErrProviderUnavailable)
	for name, fallbackErr := range map[string]error{
		"permanent": notify.Permanent(errors.New("bad number")),
		"retried":   errors.New("connection reset"), // retries used up
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			gw := &fake{name: "whatsapp_gateway", ch: notify.ChannelWhatsApp, every: down}
			r.wa.every = fallbackErr
			r.handle(gw, r.wa)
			cust := r.customer(t, r.a, "9876500009", "")
			r.send(t, r.a, sipFailed(cust))
			r.w.Settle(t)

			wa := r.rows(t, r.a)["whatsapp"]
			if wa.Status != "failed" || wa.Provider != "fake_wa" || wa.LastError == nil {
				t.Errorf("row %+v", wa)
			}
			if wa.Attempts < 1 || r.wa.count() < 1 || gw.count() < 1 {
				t.Errorf("attempts %d, fallback calls %d, gateway calls %d", wa.Attempts, r.wa.count(), gw.count())
			}
		})
	}
}
