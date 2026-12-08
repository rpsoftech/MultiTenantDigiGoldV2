package sip_test

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/eventstest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sip"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

func ist(y int, mo time.Month, d, h, m int) time.Time {
	return time.Date(y, mo, d, h, m, 0, 0, sip.IST)
}

// rates is a vendor rate source the test controls.
type rates struct {
	mu     sync.Mutex
	clock  *flowtest.Clock
	rate   int64
	open   bool
	reason string
	absent bool
}

func (r *rates) Vendor(context.Context, pricing.Metal) (pricing.VendorRate, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.absent {
		return pricing.VendorRate{}, false, nil
	}
	return pricing.VendorRate{RatePaiseG: r.rate, AsOf: r.clock.Now()}, true, nil
}

func (r *rates) Market(context.Context) (pricing.MarketState, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.absent {
		return pricing.MarketState{}, false, nil
	}
	return pricing.MarketState{Open: r.open, Reason: r.reason}, true, nil
}

func (r *rates) set(f func(r *rates)) { r.mu.Lock(); f(r); r.mu.Unlock() }

// world is one tenant with a customer, real pricing on fake rates, the real outbox and a fake payment provider.
type world struct {
	t      *testing.T
	d      *testutil.DB
	tn     testutil.Tenant
	clock  *flowtest.Clock
	rates  *rates
	prices *pricing.Service
	fake   *sip.Fake
	cal    sip.FixedCalendar
	notes  *sink
	ev     *eventstest.World
	svc    *sip.Service
}

const defaultMandate = "mandate_abc123"

// Monday 7 December 2026, 08:00 India time.
var monday8 = ist(2026, 12, 7, 8, 0)

func newWorld(t *testing.T) *world {
	t.Helper()
	d := testutil.NewDB(t)
	w := &world{t: t, d: d, clock: &flowtest.Clock{}, fake: &sip.Fake{}, cal: sip.FixedCalendar{}, notes: &sink{}}
	w.clock.Set(monday8.UTC())
	w.rates = &rates{clock: w.clock, rate: flowtest.RatePaiseG, open: true, reason: "open"}
	w.tn = d.SeedTenant(t, "Shop", "shop.test", "active")
	w.seedPricing(w.tn, "dynamic")
	w.prices = &pricing.Service{Store: pricing.PGStore{Pool: d.App}, Rates: w.rates, Now: w.clock.Now}
	w.ev = eventstest.New(t, d.App, d.Admin, w.notes) // a sender that is also a provider gets the customer messages

	reg := sip.NewRegistry()
	if err := reg.Register(w.fake); err != nil {
		t.Fatal(err)
	}
	var err error
	w.svc, err = sip.New(d.App, w.prices, reg, w.cal, w.ev.Notifier, quiet)
	if err != nil {
		t.Fatal(err)
	}
	w.svc.Now = w.clock.Now
	return w
}

func (w *world) seedPricing(tn testutil.Tenant, mode string) {
	w.t.Helper()
	for _, m := range []string{"gold", "silver"} {
		if _, err := w.d.Admin.Exec(context.Background(),
			`INSERT INTO pricing_settings (tenant_id, metal, price_mode, fixed_rate_paise_g) VALUES ($1, $2::metal_t, $3::price_mode_t, $4)`,
			tn.ID, m, mode, fixedRate(mode)); err != nil {
			w.t.Fatal(err)
		}
	}
}

func fixedRate(mode string) *int64 {
	if mode != "fixed" {
		return nil
	}
	r := flowtest.RatePaiseG
	return &r
}

// customer is a seeded customer with the principal that acts for them.
type customer struct {
	ID        int64
	UUID      string
	Principal auth.Principal
}

func (w *world) customer(tn testutil.Tenant, phone string) customer {
	w.t.Helper()
	id := w.d.SeedCustomer(w.t, tn.ID, phone)
	var u string
	if err := w.d.Admin.QueryRow(context.Background(), `SELECT uuid::text FROM customers WHERE id = $1`, id).Scan(&u); err != nil {
		w.t.Fatal(err)
	}
	return customer{ID: id, UUID: u, Principal: auth.Principal{Type: auth.SubjectCustomer, SubjectUUID: u, CustomerID: id}}
}

func (w *world) ctx() context.Context { return db.WithTenantID(context.Background(), w.tn.ID) }

func daily(at string) sip.Schedule { return sip.Schedule{Frequency: sip.Daily, RunTime: at} }

func (w *world) create(c customer, key string, amount int64, s sip.Schedule) sip.SIP {
	w.t.Helper()
	out, err := w.svc.Create(w.ctx(), c.Principal, sip.CreateInput{
		Metal: "gold", AmountPaise: amount, Schedule: s, Provider: "fake", MandateRef: defaultMandate, Key: key}, "10.0.0.1")
	if err != nil {
		w.t.Fatalf("create: %v", err)
	}
	return out
}

// at moves the clock to t.
func (w *world) at(t time.Time) { w.clock.Set(t.UTC()) }

func (w *world) tick() sip.TickResult {
	w.t.Helper()
	res, err := w.svc.Tick(context.Background())
	if err != nil {
		w.t.Fatalf("tick: %v", err)
	}
	return res
}

// settle delivers every event the scheduler saved.
func (w *world) settle() { w.t.Helper(); w.ev.Settle(w.t) }

func (w *world) count(q string, args ...any) int {
	w.t.Helper()
	var n int
	if err := w.d.Admin.QueryRow(context.Background(), q, args...).Scan(&n); err != nil {
		w.t.Fatalf("%s: %v", q, err)
	}
	return n
}

type runRow struct {
	Outcome   string
	Reason    string
	Scheduled time.Time
	Attempts  int
	Reminded  bool
}

func (w *world) runs(sipUUID string) []runRow {
	w.t.Helper()
	rows, err := w.d.Admin.Query(context.Background(), `
		SELECT r.outcome, COALESCE(r.failure_reason, ''), r.scheduled_for, r.attempts, r.reminder_sent_at IS NOT NULL
		FROM sip_runs r JOIN sips s ON s.id = r.sip_id WHERE s.uuid = $1::uuid ORDER BY r.scheduled_for`, sipUUID)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []runRow
	for rows.Next() {
		var r runRow
		if err := rows.Scan(&r.Outcome, &r.Reason, &r.Scheduled, &r.Attempts, &r.Reminded); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func (w *world) sipState(sipUUID string) (status string, failures int, reason string) {
	w.t.Helper()
	if err := w.d.Admin.QueryRow(context.Background(),
		`SELECT status::text, failure_count, COALESCE(cancel_reason, '') FROM sips WHERE uuid = $1::uuid`, sipUUID).
		Scan(&status, &failures, &reason); err != nil {
		w.t.Fatal(err)
	}
	return
}

func (w *world) balance(customerID int64) int64 {
	w.t.Helper()
	var n int64
	if err := w.d.Admin.QueryRow(context.Background(),
		`SELECT COALESCE(sum(balance_mg), 0)::bigint FROM wallet_balances WHERE wallet_id IN (SELECT id FROM wallets WHERE customer_id = $1)`, customerID).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

func (w *world) transactions() int {
	return w.count(`SELECT count(*) FROM transactions WHERE type = 'sip_buy'`)
}

// sink is the WhatsApp provider of the tests: it keeps every message it is asked to send.
type sink struct {
	mu   sync.Mutex
	msgs []notify.Message
}

func (s *sink) Name() string            { return "test_whatsapp" }
func (s *sink) Channel() notify.Channel { return notify.ChannelWhatsApp }

func (s *sink) Send(_ context.Context, m notify.Message) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.msgs = append(s.msgs, m)
	return "wamid." + m.ID, nil
}

// SendOTP is not used here: SIPs send no codes.
func (s *sink) SendOTP(context.Context, string, notify.Purpose, string) error { return nil }

func (s *sink) all() []notify.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]notify.Message(nil), s.msgs...)
}

// Count returns how many messages of the kind were sent.
func (s *sink) Count(kind string) int {
	n := 0
	for _, m := range s.all() {
		if m.Kind == kind {
			n++
		}
	}
	return n
}

// notice returns the first message of the kind and the phone it went to.
func (w *world) notice(kind string) (notify.Message, string) {
	w.t.Helper()
	for _, m := range w.notes.all() {
		if m.Kind == kind {
			return m, m.To.Phone
		}
	}
	w.t.Fatalf("no %s message", kind)
	return notify.Message{}, ""
}
