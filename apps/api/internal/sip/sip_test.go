package sip_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/eventstest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sip"
)

const rupees1000 = 100_000 // paise

func wantQty(t *testing.T, amount int64) int64 {
	t.Helper()
	q, err := pricing.QuantityForAmount(amount, flowtest.RatePaiseG)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func TestCreateReplayAndValidation(t *testing.T) {
	w := newWorld(t)
	a, b := w.customer(w.tn, "9876500001"), w.customer(w.tn, "9876500002")

	first := w.create(a, "key-1", rupees1000, daily("10:00"))
	if first.Replayed || first.Status != sip.StatusActive || first.NextRunAt == nil || !first.NextRunAt.Equal(ist(2026, 12, 7, 10, 0)) {
		t.Fatalf("first: %+v", first)
	}
	again := w.create(a, "key-1", rupees1000, daily("10:00"))
	if !again.Replayed || again.UUID != first.UUID {
		t.Fatalf("replay: %+v", again)
	}
	if n := w.count(`SELECT count(*) FROM sips`); n != 1 {
		t.Fatalf("%d sips after a replay", n)
	}
	conflicts := map[string]sip.CreateInput{
		"amount":   {Metal: "gold", AmountPaise: rupees1000 + 1, Schedule: daily("10:00"), Provider: "fake", MandateRef: defaultMandate, Key: "key-1"},
		"metal":    {Metal: "silver", AmountPaise: rupees1000, Schedule: daily("10:00"), Provider: "fake", MandateRef: defaultMandate, Key: "key-1"},
		"schedule": {Metal: "gold", AmountPaise: rupees1000, Schedule: daily("11:00"), Provider: "fake", MandateRef: defaultMandate, Key: "key-1"},
		"mandate":  {Metal: "gold", AmountPaise: rupees1000, Schedule: daily("10:00"), Provider: "fake", MandateRef: "mandate_other", Key: "key-1"},
	}
	for name, in := range conflicts {
		if _, err := w.svc.Create(w.ctx(), a.Principal, in, "10.0.0.1"); !errors.Is(err, sip.ErrKeyConflict) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Another customer of the same tenant cannot take over the key.
	if _, err := w.svc.Create(w.ctx(), b.Principal, sip.CreateInput{Metal: "gold", AmountPaise: rupees1000, Schedule: daily("10:00"),
		Provider: "fake", MandateRef: defaultMandate, Key: "key-1"}, "10.0.0.1"); !errors.Is(err, sip.ErrKeyConflict) {
		t.Errorf("other customer: %v", err)
	}

	ok := sip.CreateInput{Metal: "gold", AmountPaise: rupees1000, Schedule: daily("10:00"), Provider: "fake", MandateRef: defaultMandate, Key: "k"}
	bad := map[string]func(in *sip.CreateInput){
		"no key":           func(in *sip.CreateInput) { in.Key = "" },
		"metal":            func(in *sip.CreateInput) { in.Metal = "tin" },
		"zero amount":      func(in *sip.CreateInput) { in.AmountPaise = 0 },
		"negative amount":  func(in *sip.CreateInput) { in.AmountPaise = -5 },
		"huge amount":      func(in *sip.CreateInput) { in.AmountPaise = 1 << 50 },
		"no mandate":       func(in *sip.CreateInput) { in.MandateRef = "" },
		"unknown provider": func(in *sip.CreateInput) { in.Provider = "nope" },
		"bad provider":     func(in *sip.CreateInput) { in.Provider = "Bad Name" },
		"saturday weekly": func(in *sip.CreateInput) {
			in.Schedule = sip.Schedule{Frequency: sip.Weekly, RunTime: "10:00", DayOfWeek: 6}
		},
		"day 31": func(in *sip.CreateInput) {
			in.Schedule = sip.Schedule{Frequency: sip.Monthly, RunTime: "10:00", DayOfMonth: 31}
		},
		"bad time": func(in *sip.CreateInput) { in.Schedule.RunTime = "25:00" },
	}
	for name, mutate := range bad {
		in := ok
		mutate(&in)
		if _, err := w.svc.Create(w.ctx(), a.Principal, in, "10.0.0.1"); !errors.Is(err, sip.ErrBadRequest) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Only customers own SIPs, and a tenant is needed.
	if _, err := w.svc.Create(w.ctx(), auth.Principal{Type: auth.SubjectStaff, StaffID: 1}, ok, "10.0.0.1"); !errors.Is(err, auth.ErrForbidden) {
		t.Errorf("staff: %v", err)
	}
	if _, err := w.svc.Create(context.Background(), a.Principal, ok, "10.0.0.1"); !errors.Is(err, db.ErrNoTenant) {
		t.Errorf("no tenant: %v", err)
	}
	if n := w.count(`SELECT count(*) FROM sips`); n != 1 {
		t.Fatalf("refused requests left %d sips", n)
	}
}

func TestDebitHappyPathAndIdempotentRerun(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", rupees1000, daily("10:00"))

	// 08:00: the debit is two hours away, so the run is planned and the reminder goes out. Nothing is debited.
	if r := w.tick(); r.Planned != 1 || r.Reminders != 1 || r.Debited != 0 {
		t.Fatalf("08:00 tick: %+v", r)
	}
	w.settle()
	if w.notes.Count(notify.KindSIPReminder) != 1 || w.transactions() != 0 || len(w.fake.Calls()) != 0 {
		t.Fatalf("before the debit: %d reminders, %d transactions, %d charges", w.notes.Count(notify.KindSIPReminder), w.transactions(), len(w.fake.Calls()))
	}
	// A second tick at the same moment does nothing at all.
	if r := w.tick(); r != (sip.TickResult{}) {
		t.Fatalf("repeat tick: %+v", r)
	}

	w.at(ist(2026, 12, 7, 10, 0).Add(30 * time.Second))
	// Today's debit goes through, and tomorrow's is now inside the reminder window: planned, with its reminder.
	if r := w.tick(); r.Debited != 1 || r.Planned != 1 || r.Reminders != 1 {
		t.Fatalf("10:00 tick: %+v", r)
	}
	w.settle()

	want := wantQty(t, rupees1000)
	if got := w.balance(c.ID); got != want || want == 0 {
		t.Fatalf("balance %d mg, want %d", got, want)
	}
	if w.transactions() != 1 || w.fake.Collected() != 1 || len(w.fake.Calls()) != 1 {
		t.Fatalf("%d transactions, %d collected, %d charge calls", w.transactions(), w.fake.Collected(), len(w.fake.Calls()))
	}
	if n := w.count(`SELECT count(*) FROM payments WHERE provider = 'fake' AND provider_payment_id LIKE 'fakepay_%' AND status = 'captured' AND amount_paise = $1`, rupees1000); n != 1 {
		t.Fatalf("%d payment rows", n)
	}
	if n := w.count(`SELECT count(*) FROM transactions WHERE type = 'sip_buy' AND payment_mode = 'online' AND amount_paise = $1 AND quantity_mg = $2 AND quote_id IS NOT NULL AND idempotency_key LIKE 'sip_run:%'`, rupees1000, want); n != 1 {
		t.Fatalf("transaction has the wrong shape")
	}
	runs := w.runs(s.UUID)
	if len(runs) != 2 || runs[0].Outcome != sip.RunSuccess || !runs[0].Reminded || !runs[0].Scheduled.Equal(ist(2026, 12, 7, 10, 0)) ||
		runs[1].Outcome != sip.RunScheduled || !runs[1].Reminded {
		t.Fatalf("runs: %+v", runs)
	}
	if w.notes.Count(notify.KindSIPExecuted) != 1 {
		t.Fatalf("success notices: %d", w.notes.Count(notify.KindSIPExecuted))
	}
	n, phone := w.notice(notify.KindSIPExecuted)
	if !strings.Contains(n.Text, notify.Grams(want)) || !strings.Contains(n.Text, notify.Rupees(rupees1000)) ||
		!strings.Contains(n.Text, "Reference ") || phone != "9876500001" {
		t.Fatalf("success notice: %+v", n)
	}

	// Run the scheduler again and again: no second debit, no second entry, no second charge.
	for i := 0; i < 3; i++ {
		if r := w.tick(); r != (sip.TickResult{}) {
			t.Fatalf("rerun %d: %+v", i, r)
		}
	}
	w.settle()
	if w.transactions() != 1 || w.fake.Collected() != 1 || len(w.fake.Calls()) != 1 || w.balance(c.ID) != want {
		t.Fatal("a rerun moved money")
	}
	// Tomorrow's run is planned, so the SIP now points at the day after.
	var next time.Time
	if err := w.d.Admin.QueryRow(context.Background(), `SELECT next_run_at FROM sips WHERE uuid = $1::uuid`, s.UUID).Scan(&next); err != nil {
		t.Fatal(err)
	}
	if !next.Equal(ist(2026, 12, 9, 10, 0)) {
		t.Fatalf("next run %s", next.In(sip.IST))
	}
	eventstest.AssertNoSecrets(t, w.d.Admin, defaultMandate)
}

func TestManySchedulersPlanAndDebitOnce(t *testing.T) {
	w := newWorld(t)
	for i, phone := range []string{"9876500001", "9876500002", "9876500003"} {
		w.create(w.customer(w.tn, phone), "k"+string(rune('a'+i)), rupees1000, daily("10:00"))
	}
	w.at(ist(2026, 12, 7, 10, 1))

	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := w.svc.Tick(context.Background()); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	w.tick() // anything a busy scheduler left behind
	w.settle()

	if w.transactions() != 3 || w.fake.Collected() != 3 {
		t.Fatalf("%d transactions, %d collected, want 3 and 3", w.transactions(), w.fake.Collected())
	}
	// Three runs for today, three planned for tomorrow.
	if n := w.count(`SELECT count(*) FROM sip_runs`); n != 6 {
		t.Fatalf("%d runs", n)
	}
	if n := w.count(`SELECT count(*) FROM sip_runs WHERE outcome = 'success'`); n != 3 {
		t.Fatalf("%d successful runs", n)
	}
	if n := w.count(`SELECT count(*) FROM ledger_entries`); n != 3 {
		t.Fatalf("%d ledger entries", n)
	}
	if w.notes.Count(notify.KindSIPExecuted) != 3 {
		t.Fatalf("%d success notices", w.notes.Count(notify.KindSIPExecuted))
	}
}

// gate holds the first charge until the test lets it go, so a second scheduler can finish the same run meanwhile.
type gate struct {
	*sip.Fake
	calls   atomic.Int32
	entered chan struct{}
	release chan struct{}
}

func (g *gate) Charge(ctx context.Context, r sip.ChargeRequest) (sip.ChargeResult, error) {
	if g.calls.Add(1) == 1 {
		close(g.entered)
		<-g.release
	}
	return g.Fake.Charge(ctx, r)
}

// Two schedulers on one charging run: the one that loses the race to credit it does not count it, does not publish an
// event of its own and does not break the queue.
func TestSchedulerThatLostTheCreditRaceStaysQuiet(t *testing.T) {
	w := newWorld(t)
	g := &gate{Fake: w.fake, entered: make(chan struct{}), release: make(chan struct{})}
	reg := sip.NewRegistry()
	if err := reg.Register(g); err != nil {
		t.Fatal(err)
	}
	slow, err := sip.New(w.d.App, w.prices, reg, w.cal, w.ev.Notifier, quiet)
	if err != nil {
		t.Fatal(err)
	}
	slow.Now = w.clock.Now
	w.create(w.customer(w.tn, "9876500001"), "k", rupees1000, daily("10:00"))
	w.at(ist(2026, 12, 7, 10, 1))

	var (
		wg      sync.WaitGroup
		slowRes sip.TickResult
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		var err error
		if slowRes, err = slow.Tick(context.Background()); err != nil {
			t.Error(err)
		}
	}()
	<-g.entered // the slow scheduler is inside the provider call, the run is charging
	fast := w.tick()
	close(g.release)
	wg.Wait()

	if fast.Debited != 1 || slowRes.Debited != 0 {
		t.Fatalf("debited %d by the fast and %d by the slow scheduler, want 1 and 0", fast.Debited, slowRes.Debited)
	}
	w.settle() // fails on an event without a reference
	if w.transactions() != 1 || w.fake.Collected() != 1 || w.notes.Count(notify.KindSIPExecuted) != 1 {
		t.Fatalf("%d transactions, %d collected, %d success notices", w.transactions(), w.fake.Collected(), w.notes.Count(notify.KindSIPExecuted))
	}
}

// A run another scheduler finished between the scan and the lock is not counted again by the one that arrives late.
func TestLateSchedulerDoesNotCountFinishedRuns(t *testing.T) {
	w := newWorld(t)
	good := w.create(w.customer(w.tn, "9876500001"), "k1", rupees1000, daily("10:00"))
	bad := w.create(w.customer(w.tn, "9876500002"), "k2", rupees1000, daily("10:00"))
	w.fake.Script = func(r sip.ChargeRequest, _ int) (sip.ChargeResult, error) {
		if w.count(`SELECT count(*) FROM sip_runs r JOIN sips s ON s.id = r.sip_id WHERE r.uuid = $1::uuid AND s.uuid = $2::uuid`, r.Key, bad.UUID) == 1 {
			return sip.ChargeResult{Status: sip.ChargeFailed, FailureCode: "declined"}, nil
		}
		return sip.ChargeResult{Status: sip.ChargeSucceeded}, nil
	}
	w.at(ist(2026, 12, 7, 10, 1))
	if r := w.tick(); r.Debited != 1 || r.Failed != 1 {
		t.Fatalf("tick: %+v", r)
	}
	w.settle()
	for _, id := range []string{good.UUID, bad.UUID} {
		var runUUID string
		if err := w.d.Admin.QueryRow(context.Background(),
			`SELECT r.uuid::text FROM sip_runs r JOIN sips s ON s.id = r.sip_id WHERE s.uuid = $1::uuid ORDER BY r.scheduled_for LIMIT 1`, id).Scan(&runUUID); err != nil {
			t.Fatal(err)
		}
		out, err := w.svc.Process(db.WithTenantID(context.Background(), w.tn.ID), w.tn.ID, runUUID)
		if err != nil || out != "" {
			t.Fatalf("a finished run was reported again: %q %v", out, err)
		}
	}
	w.settle()
	if w.transactions() != 1 || w.notes.Count(notify.KindSIPExecuted) != 1 || w.notes.Count(notify.KindSIPFailed) != 1 {
		t.Fatalf("%d transactions, %d success and %d failure notices", w.transactions(), w.notes.Count(notify.KindSIPExecuted), w.notes.Count(notify.KindSIPFailed))
	}
}

func TestWeekdaysOnly(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500001")
	w.at(ist(2026, 12, 11, 12, 0)) // Friday noon
	s := w.create(c, "k", rupees1000, daily("10:00"))
	if !s.NextRunAt.Equal(ist(2026, 12, 14, 10, 0)) {
		t.Fatalf("next run %s, want Monday 10:00", s.NextRunAt.In(sip.IST))
	}

	for _, at := range []time.Time{ist(2026, 12, 12, 10, 30), ist(2026, 12, 13, 9, 0), ist(2026, 12, 13, 23, 59)} { // Sat, Sun
		w.at(at)
		if r := w.tick(); r.Debited != 0 || r.Failed != 0 || r.Skipped != 0 {
			t.Fatalf("%s: %+v", at, r)
		}
	}
	if w.transactions() != 0 || len(w.fake.Calls()) != 0 {
		t.Fatal("money moved on a weekend")
	}
	// Sunday evening the Monday debit is inside the reminder window and is planned, with its reminder.
	if n := len(w.runs(s.UUID)); n != 1 {
		t.Fatalf("%d runs by Sunday night", n)
	}
	w.at(ist(2026, 12, 14, 10, 5))
	if r := w.tick(); r.Debited != 1 {
		t.Fatalf("monday: %+v", r)
	}
	for _, r := range w.runs(s.UUID) {
		if !sip.IsWeekday(r.Scheduled) {
			t.Fatalf("run planned on a weekend: %s", r.Scheduled.In(sip.IST))
		}
	}
}

func TestWeeklyAndMonthlySchedules(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500001")
	// 5 December 2026 is a Saturday: a monthly SIP for day 5 debits on Monday the 7th.
	w.at(ist(2026, 12, 1, 9, 0))
	monthly := w.create(c, "m", rupees1000, sip.Schedule{Frequency: sip.Monthly, RunTime: "10:00", DayOfMonth: 5})
	weekly := w.create(c, "w", rupees1000, sip.Schedule{Frequency: sip.Weekly, RunTime: "10:00", DayOfWeek: 3}) // Wednesday
	if !monthly.NextRunAt.Equal(ist(2026, 12, 7, 10, 0)) || !weekly.NextRunAt.Equal(ist(2026, 12, 2, 10, 0)) {
		t.Fatalf("monthly %s weekly %s", monthly.NextRunAt.In(sip.IST), weekly.NextRunAt.In(sip.IST))
	}
	for _, at := range []time.Time{ist(2026, 12, 2, 10, 5), ist(2026, 12, 7, 10, 5), ist(2026, 12, 9, 10, 5)} {
		w.at(at)
		w.tick()
	}
	if got := w.runs(weekly.UUID); len(got) != 2 || got[0].Outcome != sip.RunSuccess || got[1].Outcome != sip.RunSuccess ||
		!got[0].Scheduled.Equal(ist(2026, 12, 2, 10, 0)) || !got[1].Scheduled.Equal(ist(2026, 12, 9, 10, 0)) {
		t.Fatalf("weekly runs: %+v", got)
	}
	if got := w.runs(monthly.UUID); len(got) != 1 || got[0].Outcome != sip.RunSuccess || !got[0].Scheduled.Equal(ist(2026, 12, 7, 10, 0)) {
		t.Fatalf("monthly runs: %+v", got)
	}
}

func TestReminderComesOnceAndBeforeTheDebit(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500001")
	_ = w.create(c, "k", rupees1000, daily("10:00"))

	// A SIP whose debit is more than a day away has no reminder yet: created at 11:00, first debit tomorrow 10:00.
	w.at(ist(2026, 12, 7, 11, 0))
	far := w.create(w.customer(w.tn, "9876500002"), "k2", rupees1000, daily("10:00"))
	w.at(ist(2026, 12, 7, 8, 0))
	w.tick()
	w.settle()
	if got := w.runs(far.UUID); len(got) != 0 {
		t.Fatalf("a debit 26 hours away was planned: %+v", got)
	}
	for i := 0; i < 3; i++ {
		w.tick()
	}
	w.settle()
	if w.notes.Count(notify.KindSIPReminder) != 1 {
		t.Fatalf("%d reminders after repeated ticks", w.notes.Count(notify.KindSIPReminder))
	}
	n, phone := w.notice(notify.KindSIPReminder)
	if !strings.Contains(n.Text, notify.Rupees(rupees1000)) || !strings.Contains(n.Text, notify.When(ist(2026, 12, 7, 10, 0))) || phone != "9876500001" {
		t.Fatalf("reminder: %+v", n)
	}
	// Once its debit is inside the window the second SIP gets its own reminder, before its debit.
	w.at(ist(2026, 12, 7, 10, 30))
	w.tick()
	w.settle()
	// First sip: today's (08:00) and tomorrow's (10:30). Second sip: tomorrow's (10:30).
	if w.notes.Count(notify.KindSIPReminder) != 3 {
		t.Fatalf("%d reminders", w.notes.Count(notify.KindSIPReminder))
	}
	for _, r := range w.runs(far.UUID) {
		if !r.Reminded {
			t.Fatalf("run without a reminder: %+v", r)
		}
	}
	if w.transactions() != 1 {
		t.Fatalf("%d transactions: only the first sip is due", w.transactions())
	}
}

func TestFailedDebitsCancelAfterThree(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", rupees1000, daily("10:00"))
	w.fake.Script = func(sip.ChargeRequest, int) (sip.ChargeResult, error) {
		return sip.ChargeResult{Status: sip.ChargeFailed, FailureCode: "insufficient_funds"}, nil
	}

	for i, day := range []int{7, 8, 9} {
		w.at(ist(2026, 12, day, 8, 0))
		w.tick()
		w.at(ist(2026, 12, day, 10, 5))
		if r := w.tick(); r.Failed != 1 {
			t.Fatalf("day %d: %+v", day, r)
		}
		status, failures, _ := w.sipState(s.UUID)
		if failures != i+1 || (i < 2 && status != sip.StatusActive) {
			t.Fatalf("after failure %d: %s with %d failures", i+1, status, failures)
		}
	}
	status, failures, reason := w.sipState(s.UUID)
	if status != sip.StatusCancelled || failures != 3 || reason != sip.CancelFailedDebits {
		t.Fatalf("after three failures: %s %d %q", status, failures, reason)
	}
	w.settle()
	if w.notes.Count(notify.KindSIPFailed) != 3 || w.notes.Count(notify.KindSIPCancelled) != 1 {
		t.Fatalf("%d failure notices, %d cancel notices", w.notes.Count(notify.KindSIPFailed), w.notes.Count(notify.KindSIPCancelled))
	}
	for _, n := range w.notes.all() {
		if n.Kind == notify.KindSIPFailed && !strings.Contains(n.Text, "not enough balance") {
			t.Fatalf("failure notice: %+v", n)
		}
		if n.Kind == notify.KindSIPCancelled && !strings.Contains(n.Text, "three debits in a row failed") {
			t.Fatalf("cancel notice: %+v", n)
		}
	}
	// A cancelled SIP never debits again, and no money moved at all.
	w.at(ist(2026, 12, 10, 10, 5))
	// The run planned before the cancellation ends as skipped, and nothing new is planned.
	if r := w.tick(); r.Skipped != 1 || r.Planned != 0 || r.Debited != 0 || r.Failed != 0 {
		t.Fatalf("cancelled SIP ran: %+v", r)
	}
	if r := w.tick(); r != (sip.TickResult{}) {
		t.Fatalf("cancelled SIP ran again: %+v", r)
	}
	if w.transactions() != 0 || w.fake.Collected() != 0 || w.balance(c.ID) != 0 {
		t.Fatal("a failed debit moved metal")
	}
	if _, err := w.svc.Resume(w.ctx(), c.Principal, s.UUID, "10.0.0.1"); !errors.Is(err, sip.ErrBadState) {
		t.Fatalf("resume of a cancelled sip: %v", err)
	}
}

func TestSuccessResetsTheFailureCount(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", rupees1000, daily("10:00"))
	outcomes := []bool{false, false, true, false, false} // fail, fail, ok, fail, fail: never three in a row
	w.fake.Script = func(req sip.ChargeRequest, call int) (sip.ChargeResult, error) {
		if outcomes[call-1] {
			return sip.ChargeResult{Status: sip.ChargeSucceeded}, nil
		}
		return sip.ChargeResult{Status: sip.ChargeFailed, FailureCode: "mandate_revoked"}, nil
	}
	for day := 7; day <= 11; day++ {
		w.at(ist(2026, 12, day, 8, 0))
		w.tick()
		w.at(ist(2026, 12, day, 10, 5))
		w.tick()
	}
	status, failures, _ := w.sipState(s.UUID)
	if status != sip.StatusActive || failures != 2 {
		t.Fatalf("%s with %d failures", status, failures)
	}
	if w.transactions() != 1 {
		t.Fatalf("%d transactions", w.transactions())
	}
}

func TestProviderFailureCodeIsSanitised(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", rupees1000, daily("10:00"))
	w.fake.Script = func(sip.ChargeRequest, int) (sip.ChargeResult, error) {
		return sip.ChargeResult{Status: sip.ChargeFailed, FailureCode: "Card 4111 declined, call 9876500001"}, nil
	}
	w.at(ist(2026, 12, 7, 10, 5))
	w.tick()
	if got := w.runs(s.UUID); got[0].Outcome != sip.RunFailed || got[0].Reason != "payment_failed" {
		t.Fatalf("runs: %+v", got)
	}
}

// useFixedTenant moves the world to a tenant that prices at a fixed rate.
func (w *world) useFixedTenant() {
	w.t.Helper()
	tn := w.d.SeedTenant(w.t, "Fixed Shop", "fixed.test", "active")
	w.seedPricing(tn, "fixed")
	w.tn = tn
}

func TestFixedPriceTenantSkipsHolidays(t *testing.T) {
	w := newWorld(t)
	w.useFixedTenant()
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", rupees1000, daily("10:00"))
	w.cal["2026-12-08"] = true // Tuesday is a holiday

	w.at(ist(2026, 12, 7, 10, 5))
	w.tick()
	w.at(ist(2026, 12, 8, 8, 0))
	w.tick()
	w.at(ist(2026, 12, 8, 10, 5))
	if r := w.tick(); r.Skipped != 1 || r.Debited != 0 || r.Failed != 0 {
		t.Fatalf("holiday tick: %+v", r)
	}
	if w.transactions() != 1 {
		t.Fatalf("%d transactions, want only Monday's", w.transactions())
	}
	w.at(ist(2026, 12, 9, 8, 0))
	w.tick()
	w.at(ist(2026, 12, 9, 10, 5))
	if r := w.tick(); r.Debited != 1 {
		t.Fatalf("wednesday: %+v", r)
	}
	got := w.runs(s.UUID)
	if len(got) != 4 || got[0].Outcome != sip.RunSuccess || got[1].Outcome != sip.RunSkippedHoliday || got[2].Outcome != sip.RunSuccess {
		t.Fatalf("runs: %+v", got)
	}
	// The holiday was no strike, and the provider was never asked on it.
	if _, failures, _ := w.sipState(s.UUID); failures != 0 {
		t.Fatalf("%d failures after a holiday", failures)
	}
	if len(w.fake.Calls()) != 2 {
		t.Fatalf("%d provider calls, want 2", len(w.fake.Calls()))
	}
}

// A dynamic price tenant is not stopped by the holiday calendar itself: it follows the vendor market.
func TestDynamicTenantIgnoresTheHolidayCalendarButFollowsTheMarket(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500001")
	w.create(c, "k", rupees1000, daily("10:00"))
	w.cal["2026-12-07"] = true
	w.at(ist(2026, 12, 7, 10, 5))
	if r := w.tick(); r.Debited != 1 {
		t.Fatalf("dynamic tenant on a calendar holiday with an open market: %+v", r)
	}
}

func TestDynamicTenantWaitsForTheMarketThenSkips(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", rupees1000, daily("10:00"))
	w.rates.set(func(r *rates) { r.open, r.reason = false, "holiday" })

	w.at(ist(2026, 12, 7, 8, 0))
	w.tick()
	// The market is closed at 10:05: the debit waits and nothing is collected. No strike.
	w.at(ist(2026, 12, 7, 10, 5))
	w.tick()
	w.tick()
	if got := w.runs(s.UUID); got[0].Outcome != sip.RunScheduled || got[0].Attempts == 0 {
		t.Fatalf("waiting run: %+v", got)
	}
	if len(w.fake.Calls()) != 0 {
		t.Fatal("the provider was asked while the market was closed")
	}
	// The market opens again within the allowed delay: the debit goes through at the new price.
	w.at(ist(2026, 12, 7, 11, 0))
	w.rates.set(func(r *rates) { r.open, r.reason = true, "open" })
	if r := w.tick(); r.Debited != 1 {
		t.Fatalf("after reopening: %+v", r)
	}

	// Next day it stays closed past the allowed delay: skipped, not failed.
	w.at(ist(2026, 12, 8, 8, 0))
	w.rates.set(func(r *rates) { r.open, r.reason = false, "holiday" })
	w.tick()
	w.at(ist(2026, 12, 8, 10, 5))
	w.tick()
	w.at(ist(2026, 12, 8, 17, 0))
	if r := w.tick(); r.Skipped != 1 || r.Failed != 0 {
		t.Fatalf("late tick: %+v", r)
	}
	got := w.runs(s.UUID)
	if len(got) < 2 || got[1].Outcome != sip.RunSkippedMarket {
		t.Fatalf("runs: %+v", got)
	}
	if _, failures, _ := w.sipState(s.UUID); failures != 0 {
		t.Fatalf("%d failures", failures)
	}
}

type unknownCalendar struct{}

func (unknownCalendar) IsHoliday(context.Context, time.Time) (bool, bool, error) {
	return false, false, nil
}

func TestFixedPriceHolidayUnknownWaits(t *testing.T) {
	w := newWorld(t)
	w.useFixedTenant()
	w.svc.Calendar = unknownCalendar{}
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", rupees1000, daily("10:00"))
	w.at(ist(2026, 12, 7, 10, 5))
	w.tick()
	if got := w.runs(s.UUID); got[0].Outcome != sip.RunScheduled || len(w.fake.Calls()) != 0 {
		t.Fatalf("runs %+v, %d charges", got, len(w.fake.Calls()))
	}
	w.svc.Calendar = w.cal
	if r := w.tick(); r.Debited != 1 {
		t.Fatalf("once known: %+v", r)
	}
}

func TestRunFoundTooLateIsSkippedNotDebited(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", rupees1000, daily("10:00"))
	// The scheduler was down all of Monday, Tuesday and Wednesday; it is back on Thursday 08:00.
	w.at(ist(2026, 12, 10, 8, 0))
	w.tick()
	got := w.runs(s.UUID)
	if len(got) != 4 { // Mon, Tue, Wed skipped late, Thu planned
		t.Fatalf("runs: %+v", got)
	}
	for _, r := range got[:3] {
		if r.Outcome != sip.RunSkippedLate {
			t.Fatalf("missed run: %+v", r)
		}
	}
	if got[3].Outcome != sip.RunScheduled || !got[3].Scheduled.Equal(ist(2026, 12, 10, 10, 0)) {
		t.Fatalf("thursday: %+v", got[3])
	}
	if w.transactions() != 0 || len(w.fake.Calls()) != 0 {
		t.Fatal("a missed debit was collected late")
	}
	if _, failures, _ := w.sipState(s.UUID); failures != 0 {
		t.Fatalf("%d failures", failures)
	}
	w.at(ist(2026, 12, 10, 10, 5))
	if r := w.tick(); r.Debited != 1 {
		t.Fatalf("thursday: %+v", r)
	}
}

func TestPendingAndUnreachableProviderResumeWithoutDoubleCharging(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", rupees1000, daily("10:00"))
	w.fake.Script = func(_ sip.ChargeRequest, call int) (sip.ChargeResult, error) {
		switch call {
		case 1:
			return sip.ChargeResult{}, errors.New("gateway timeout")
		case 2, 3:
			return sip.ChargeResult{Status: sip.ChargePending}, nil
		}
		return sip.ChargeResult{Status: sip.ChargeSucceeded}, nil
	}
	w.at(ist(2026, 12, 7, 10, 5))
	for i := 0; i < 2; i++ { // timeout, then pending
		if r := w.tick(); r.Debited != 0 || r.Failed != 0 {
			t.Fatalf("tick %d: %+v", i, r)
		}
		if got := w.runs(s.UUID); got[0].Outcome != sip.RunCharging {
			t.Fatalf("tick %d runs: %+v", i, got)
		}
	}
	w.tick() // pending again
	if w.transactions() != 0 {
		t.Fatal("credited before the money was collected")
	}
	if r := w.tick(); r.Debited != 1 {
		t.Fatalf("settled tick: %+v", r)
	}
	calls := w.fake.Calls()
	if len(calls) != 4 || w.fake.Collected() != 1 || w.transactions() != 1 {
		t.Fatalf("%d calls, %d collected, %d transactions", len(calls), w.fake.Collected(), w.transactions())
	}
	for _, c := range calls {
		if c.Key != calls[0].Key || c.AmountPaise != rupees1000 {
			t.Fatalf("calls did not share one key: %+v", calls)
		}
	}
}

func TestCollectedMoneyThatCannotBeCreditedIsRefunded(t *testing.T) {
	w := newWorld(t)
	w.svc.MaxChargeAttempts = 2
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", rupees1000, daily("10:00"))
	// The provider takes minutes to answer: the first quote lapses and the vendor rate is gone when we price again.
	w.fake.Script = func(sip.ChargeRequest, int) (sip.ChargeResult, error) {
		w.clock.Advance(5 * time.Minute)
		w.rates.set(func(r *rates) { r.absent = true })
		return sip.ChargeResult{Status: sip.ChargeSucceeded}, nil
	}
	w.at(ist(2026, 12, 7, 10, 5))
	for i := 0; i < 4; i++ {
		w.tick()
	}
	w.settle()
	got := w.runs(s.UUID)
	if got[0].Outcome != sip.RunFailed || got[0].Reason != sip.ReasonFulfilmentFailed {
		t.Fatalf("runs: %+v", got)
	}
	if refunds := w.fake.Refunds(); len(refunds) != 1 || refunds[0].AmountPaise != rupees1000 || refunds[0].ProviderPaymentID == "" {
		t.Fatalf("refunds: %+v", refunds)
	}
	if w.transactions() != 0 || w.balance(c.ID) != 0 {
		t.Fatal("metal credited for a refunded debit")
	}
	// Our own failure to credit is no strike against the customer.
	if status, failures, _ := w.sipState(s.UUID); failures != 0 || status != sip.StatusActive {
		t.Fatalf("%s with %d failures", status, failures)
	}
	if w.notes.Count(notify.KindSIPFailed) != 1 {
		t.Fatalf("%d failure notices", w.notes.Count(notify.KindSIPFailed))
	}
	if w.fake.Collected() != 1 {
		t.Fatalf("collected %d: the charge must happen once", w.fake.Collected())
	}
}

// Waiting for the market before the debit must not use up the retries of the credit after it: the first credit
// error of a debit that waited is retried, not refunded.
func TestMarketWaitsDoNotCountAsCreditAttempts(t *testing.T) {
	w := newWorld(t)
	w.svc.MaxChargeAttempts = 1
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", rupees1000, daily("10:00"))
	w.rates.set(func(r *rates) { r.open, r.reason = false, "holiday" })
	w.at(ist(2026, 12, 7, 10, 5))
	w.tick()
	w.at(ist(2026, 12, 7, 10, 10))
	w.tick()
	w.at(ist(2026, 12, 7, 10, 15))
	w.tick()
	if got := w.runs(s.UUID); got[0].Outcome != sip.RunScheduled || got[0].Attempts < 3 {
		t.Fatalf("waiting run: %+v", got)
	}
	// The market opens; the provider takes minutes and the vendor rate is gone when the metal is priced again.
	w.rates.set(func(r *rates) { r.open, r.reason = true, "open" })
	w.fake.Script = func(sip.ChargeRequest, int) (sip.ChargeResult, error) {
		w.clock.Advance(5 * time.Minute)
		w.rates.set(func(r *rates) { r.absent = true })
		return sip.ChargeResult{Status: sip.ChargeSucceeded}, nil
	}
	w.at(ist(2026, 12, 7, 10, 20))
	if _, err := w.svc.Tick(context.Background()); err != nil {
		t.Fatalf("a credit error that may pass is reported, not fatal to the tick: %v", err)
	}
	got := w.runs(s.UUID)
	if got[0].Outcome != sip.RunCharging || len(w.fake.Refunds()) != 0 {
		t.Fatalf("the first credit error refunded after market waits: %+v, %d refunds", got, len(w.fake.Refunds()))
	}
	if got[0].Attempts != 1 {
		t.Fatalf("attempts %d: the waits were counted with the credit retries", got[0].Attempts)
	}
	// The rate comes back and the same payment is credited.
	w.rates.set(func(r *rates) { r.absent = false })
	if r := w.tick(); r.Debited != 1 {
		t.Fatalf("after the rate returned: %+v", r)
	}
	if w.transactions() != 1 || w.fake.Collected() != 1 || len(w.fake.Refunds()) != 0 {
		t.Fatalf("%d transactions, %d collected, %d refunds", w.transactions(), w.fake.Collected(), len(w.fake.Refunds()))
	}
}

func TestRefundThatFailsIsRetried(t *testing.T) {
	w := newWorld(t)
	w.svc.MaxChargeAttempts = 1
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", rupees1000, daily("10:00"))
	w.fake.Script = func(sip.ChargeRequest, int) (sip.ChargeResult, error) {
		w.clock.Advance(5 * time.Minute)
		w.rates.set(func(r *rates) { r.absent = true })
		return sip.ChargeResult{Status: sip.ChargeSucceeded}, nil
	}
	w.fake.RefundErr = errors.New("gateway down")
	w.at(ist(2026, 12, 7, 10, 5))
	w.tick()
	w.tick()
	if got := w.runs(s.UUID); got[0].Outcome != sip.RunRefunding {
		t.Fatalf("runs: %+v", got)
	}
	w.fake.RefundErr = nil
	w.tick()
	if got := w.runs(s.UUID); got[0].Outcome != sip.RunFailed || len(w.fake.Refunds()) != 1 {
		t.Fatalf("runs: %+v, %d refunds", got, len(w.fake.Refunds()))
	}
}

func TestPauseResumeCancel(t *testing.T) {
	w := newWorld(t)
	a, b := w.customer(w.tn, "9876500001"), w.customer(w.tn, "9876500002")
	s := w.create(a, "k", rupees1000, daily("10:00"))

	// Someone else's SIP is not found, whatever you try.
	for name, f := range map[string]func() error{
		"get":    func() error { _, err := w.svc.Get(w.ctx(), b.Principal, s.UUID); return err },
		"pause":  func() error { _, err := w.svc.Pause(w.ctx(), b.Principal, s.UUID, "1.1.1.1"); return err },
		"cancel": func() error { _, err := w.svc.Cancel(w.ctx(), b.Principal, s.UUID, "1.1.1.1"); return err },
		"junk":   func() error { _, err := w.svc.Get(w.ctx(), a.Principal, "not-a-uuid"); return err },
	} {
		if err := f(); !errors.Is(err, sip.ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if list, err := w.svc.List(w.ctx(), b.Principal); err != nil || len(list) != 0 {
		t.Fatalf("list of another customer: %v %v", list, err)
	}
	if list, err := w.svc.List(w.ctx(), a.Principal); err != nil || len(list) != 1 {
		t.Fatalf("own list: %v %v", list, err)
	}

	// The 10:00 run is planned at 08:00, then the customer pauses: the run ends skipped, nothing is debited.
	w.tick()
	if p, err := w.svc.Pause(w.ctx(), a.Principal, s.UUID, "1.1.1.1"); err != nil || p.Status != sip.StatusPaused {
		t.Fatalf("pause: %+v %v", p, err)
	}
	if p, err := w.svc.Pause(w.ctx(), a.Principal, s.UUID, "1.1.1.1"); err != nil || p.Status != sip.StatusPaused {
		t.Fatalf("second pause: %+v %v", p, err)
	}
	w.at(ist(2026, 12, 7, 10, 5))
	if r := w.tick(); r.Skipped != 1 || r.Debited != 0 {
		t.Fatalf("paused tick: %+v", r)
	}
	if got := w.runs(s.UUID); got[0].Outcome != sip.RunSkippedInactive || len(w.fake.Calls()) != 0 {
		t.Fatalf("runs: %+v", got)
	}
	// While paused nothing is planned; resuming picks the next time.
	w.at(ist(2026, 12, 8, 9, 0))
	w.tick()
	if got := w.runs(s.UUID); len(got) != 1 {
		t.Fatalf("planned while paused: %+v", got)
	}
	r, err := w.svc.Resume(w.ctx(), a.Principal, s.UUID, "1.1.1.1")
	if err != nil || r.Status != sip.StatusActive || r.NextRunAt == nil || !r.NextRunAt.Equal(ist(2026, 12, 8, 10, 0)) {
		t.Fatalf("resume: %+v %v", r, err)
	}
	w.at(ist(2026, 12, 8, 10, 5))
	if res := w.tick(); res.Debited != 1 {
		t.Fatalf("after resume: %+v", res)
	}
	// Cancel is final, idempotent and tells the customer.
	for i := 0; i < 2; i++ {
		c, err := w.svc.Cancel(w.ctx(), a.Principal, s.UUID, "1.1.1.1")
		if err != nil || c.Status != sip.StatusCancelled || c.CancelReason != sip.CancelByCustomer {
			t.Fatalf("cancel %d: %+v %v", i, c, err)
		}
	}
	w.settle()
	if w.notes.Count(notify.KindSIPCancelled) != 1 {
		t.Fatalf("%d cancel notices", w.notes.Count(notify.KindSIPCancelled))
	}
	if _, err := w.svc.Pause(w.ctx(), a.Principal, s.UUID, "1.1.1.1"); !errors.Is(err, sip.ErrBadState) {
		t.Fatalf("pause of a cancelled sip: %v", err)
	}
	w.at(ist(2026, 12, 9, 10, 5))
	if r := w.tick(); r.Debited != 0 || w.transactions() != 1 {
		t.Fatalf("cancelled sip debited: %+v", r)
	}
}

func TestTenantsStayApart(t *testing.T) {
	w := newWorld(t)
	b := w.d.SeedTenant(t, "Shop B", "b.test", "active")
	w.seedPricing(b, "dynamic")
	ca := w.customer(w.tn, "9876500001")
	cb := w.customer(b, "9876500001") // same phone, other tenant: another customer
	sa := w.create(ca, "same-key", rupees1000, daily("10:00"))
	sb, err := w.svc.Create(db.WithTenantID(context.Background(), b.ID), cb.Principal, sip.CreateInput{
		Metal: "gold", AmountPaise: 2 * rupees1000, Schedule: daily("10:00"), Provider: "fake", MandateRef: "mandate_b", Key: "same-key"}, "1.1.1.1")
	if err != nil || sb.UUID == sa.UUID || sb.Replayed {
		t.Fatalf("the same key in another tenant: %+v %v", sb, err)
	}
	// Tenant A cannot see or touch B's SIP.
	if _, err := w.svc.Get(w.ctx(), ca.Principal, sb.UUID); !errors.Is(err, sip.ErrNotFound) {
		t.Fatalf("cross tenant get: %v", err)
	}
	w.at(ist(2026, 12, 7, 10, 5))
	if r := w.tick(); r.Debited != 2 {
		t.Fatalf("tick: %+v", r)
	}
	if w.balance(ca.ID) != wantQty(t, rupees1000) || w.balance(cb.ID) != wantQty(t, 2*rupees1000) {
		t.Fatalf("balances %d %d", w.balance(ca.ID), w.balance(cb.ID))
	}
	// Row-level security: without a tenant, and without the scan permission, the application role sees nothing.
	var n int
	if err := w.d.App.WithTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM sips`).Scan(&n)
	}); err != nil || n != 0 {
		t.Fatalf("sips visible without a tenant: %d %v", n, err)
	}
}

// A reminder is sent before a debit. A run found already due (nobody planned it earlier) is debited without one:
// there is no "before" left, and a reminder after the fact would only confuse the customer.
func TestNoReminderForARunThatIsAlreadyDue(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", rupees1000, daily("10:00"))
	w.at(ist(2026, 12, 7, 10, 5))
	w.tick()
	w.settle()
	got := w.runs(s.UUID)
	if got[0].Outcome != sip.RunSuccess || got[0].Reminded {
		t.Fatalf("due run: %+v", got[0])
	}
	if w.notes.Count(notify.KindSIPReminder) != 1 { // only tomorrow's
		t.Fatalf("%d reminders", w.notes.Count(notify.KindSIPReminder))
	}
	if n, _ := w.notice(notify.KindSIPReminder); !strings.Contains(n.Text, notify.When(ist(2026, 12, 8, 10, 0))) {
		t.Fatalf("reminder: %s", n.Text)
	}
}

// Every message to the customer is one notification event saved in the transaction of the change it tells about. The
// only other event of a successful debit is sip.executed for the shop's own systems. Events carry ids and display
// values only.
func TestMessagesAreSavedWithTheChange(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500001")
	w.create(c, "k", rupees1000, daily("10:00"))
	w.at(ist(2026, 12, 7, 10, 5))
	w.tick() // reminder for tomorrow, then today's debit
	if n := w.count(`SELECT count(*) FROM events WHERE event_type NOT IN ('notification.send', 'sip.executed')`); n != 0 {
		t.Fatalf("%d events of another type", n)
	}
	if n := w.count(`SELECT count(*) FROM events WHERE event_type = 'sip.executed'`); n != 1 {
		t.Fatalf("%d sip.executed events, want one", n)
	}
	if n := w.count(`SELECT count(*) FROM events WHERE payload::text LIKE '%9876500001%' OR payload::text LIKE '%mandate%'`); n != 0 {
		t.Fatalf("%d events carry a phone or mandate", n)
	}
	rows, err := w.d.Admin.Query(context.Background(), `SELECT payload::text FROM events WHERE event_type = 'notification.send' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var payloads []string
	for rows.Next() {
		var p string
		if err := rows.Scan(&p); err != nil {
			t.Fatal(err)
		}
		payloads = append(payloads, p)
	}
	if len(payloads) != 2 {
		t.Fatalf("%d events, want a reminder and a success: %v", len(payloads), payloads)
	}
	for _, p := range payloads {
		if strings.Contains(p, "9876500001") || strings.Contains(p, "mandate") {
			t.Fatalf("an event carries a phone or mandate: %s", p)
		}
	}
	if !strings.Contains(payloads[0], notify.KindSIPReminder) || !strings.Contains(payloads[0], c.UUID) ||
		!strings.Contains(payloads[1], notify.KindSIPExecuted) || !strings.Contains(payloads[1], `"reference"`) {
		t.Fatalf("payloads: %v", payloads)
	}
	w.settle()
	if w.notes.Count(notify.KindSIPReminder) != 1 || w.notes.Count(notify.KindSIPExecuted) != 1 {
		t.Fatalf("%d reminders, %d success messages", w.notes.Count(notify.KindSIPReminder), w.notes.Count(notify.KindSIPExecuted))
	}
}

// A customer who cancels is told so, in the words for a cancel by the customer.
func TestCancelByCustomerMessage(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", rupees1000, daily("10:00"))
	if _, err := w.svc.Cancel(w.ctx(), c.Principal, s.UUID, "10.0.0.1"); err != nil {
		t.Fatal(err)
	}
	w.settle()
	n, phone := w.notice(notify.KindSIPCancelled)
	if !strings.Contains(n.Text, "you cancelled it") || !strings.Contains(n.Text, notify.Rupees(rupees1000)) || phone != "9876500001" {
		t.Fatalf("cancel message: %+v", n)
	}
}
