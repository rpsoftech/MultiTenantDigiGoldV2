package sip

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notifydelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sip/sipdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/telemetry"
)

// Run outcomes, matching the check constraint on sip_runs.
const (
	RunScheduled       = "scheduled"
	RunCharging        = "charging"
	RunRefunding       = "refunding"
	RunSuccess         = "success"
	RunFailed          = "failed"
	RunSkippedHoliday  = "skipped_holiday"
	RunSkippedMarket   = "skipped_market"
	RunSkippedLate     = "skipped_late"
	RunSkippedInactive = "skipped_inactive"
)

// Why a debit failed. Provider codes are stored as they come, when they are short machine codes.
const (
	ReasonFulfilmentFailed = "fulfilment_failed" // money collected, metal could not be credited, money given back
	reasonPricing          = "pricing_rejected"
)

// How a run that keeps failing waits. The first tries are free, so a short outage costs nothing; after them the wait
// doubles from retryFirstWait up to retryMaxWait.
const (
	retryFreeTries = 3
	retryFirstWait = time.Minute
	retryMaxWait   = 15 * time.Minute
)

// TickResult counts what one Tick did.
type TickResult struct {
	Planned   int // runs created
	Reminders int // reminder events saved
	Debited   int // runs that ended in success
	Failed    int // runs that ended in failure
	Skipped   int // runs that ended without a debit and without a strike
}

// Tick plans the debits that are close and processes the runs that are due, once, for every tenant. It is safe to
// call as often as you like and from several processes: planning is guarded by the unique (sip, time) key and the
// SIP row lock, every state change of a run is a compare-and-set, the provider call repeats under the run's key and
// the ledger entry sits under an idempotency key derived from the run. A second Tick over the same moment does nothing.
func (s *Service) Tick(ctx context.Context) (TickResult, error) {
	// The change log records the scheduler as the author of every write it makes.
	ctx = db.WithActor(ctx, db.Actor{Kind: db.ActorSystem, Ref: "sip.scheduler"})
	var res TickResult
	now := s.now()
	horizon := now.Add(s.reminderLead())

	// A SIP that was found long after its time is planned one step at a time, so keep going while there is work.
	for round := 0; round < 100; round++ {
		due, err := s.scanSIPs(ctx, horizon)
		if err != nil {
			return res, err
		}
		planned := 0
		for _, t := range due {
			n, rem, err := s.plan(db.WithTenantID(ctx, t.TenantID), t.TenantID, t.UUID, now, horizon)
			if err != nil {
				s.Log.ErrorContext(ctx, "sip planning failed", "sip", t.UUID, "error", err)
				continue
			}
			planned += n
			res.Planned += n
			res.Reminders += rem
		}
		if planned == 0 {
			break
		}
	}

	runs, err := s.scanRuns(ctx, now)
	if err != nil {
		return res, err
	}
	for _, r := range runs {
		out, err := s.process(db.WithTenantID(ctx, r.TenantID), r.TenantID, r.UUID)
		if err != nil {
			s.Log.ErrorContext(ctx, "sip run failed to process, will retry", "run", r.UUID, "error", err)
		}
		if err != nil || out == RunScheduled || out == RunCharging {
			if derr := s.delay(db.WithTenantID(ctx, r.TenantID), r.UUID, err != nil); derr != nil {
				s.Log.ErrorContext(ctx, "sip run could not be delayed", "run", r.UUID, "error", derr)
			}
		}
		if err != nil {
			continue
		}
		switch out {
		case RunSuccess:
			res.Debited++
		case RunFailed:
			res.Failed++
		case RunSkippedHoliday, RunSkippedMarket, RunSkippedLate, RunSkippedInactive:
			res.Skipped++
		}
	}
	return res, nil
}

// Run calls Tick every interval until ctx ends. Errors are logged; the next tick tries again.
func (s *Service) Run(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if res, err := s.Tick(ctx); err != nil {
			s.Log.ErrorContext(ctx, "sip tick failed", "error", err)
		} else if res != (TickResult{}) {
			s.Log.InfoContext(ctx, "sip tick", "planned", res.Planned, "reminders", res.Reminders, "debited", res.Debited,
				"failed", res.Failed, "skipped", res.Skipped)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

type target struct {
	TenantID int64
	UUID     string
}

func (s *Service) scanSIPs(ctx context.Context, horizon time.Time) ([]target, error) {
	var out []target
	err := s.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := sipdb.New(tx)
		if err := q.SetSIPScan(ctx); err != nil {
			return err
		}
		rows, err := q.ScanDueSIPs(ctx, sipdb.ScanDueSIPsParams{Horizon: &horizon, MaxRows: s.batch()})
		for _, r := range rows {
			out = append(out, target{r.TenantID, r.Uuid})
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("sip: scan sips: %w", err)
	}
	return out, nil
}

func (s *Service) scanRuns(ctx context.Context, now time.Time) ([]target, error) {
	var out []target
	err := s.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := sipdb.New(tx)
		if err := q.SetSIPScan(ctx); err != nil {
			return err
		}
		rows, err := q.ScanOpenRuns(ctx, sipdb.ScanOpenRunsParams{Now: now, MaxRows: s.batch()})
		for _, r := range rows {
			out = append(out, target{r.TenantID, r.Uuid})
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("sip: scan runs: %w", err)
	}
	return out, nil
}

// delay puts a run that stays open behind the others, and makes one that keeps failing wait.
func (s *Service) delay(ctx context.Context, runUUID string, failed bool) error {
	return s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return sipdb.New(tx).DelayRun(ctx, sipdb.DelayRunParams{
			Failed: failed, Now: s.now(), FreeTries: retryFreeTries, FirstWaitSecs: retryFirstWait.Seconds(),
			MaxWaitSecs: retryMaxWait.Seconds(), Uuid: runUUID})
	})
}

// plan creates the run of a SIP's next debit, saves its reminder and moves the SIP to the debit after it, all in one
// transaction. It returns how many runs and reminders it made: zero when the SIP was not due or another scheduler
// holds it.
func (s *Service) plan(ctx context.Context, tenantID int64, sipUUID string, now, horizon time.Time) (runs, reminders int, err error) {
	var ref, lost events.Ref
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := sipdb.New(tx)
		row, err := q.LockDueSIP(ctx, sipdb.LockDueSIPParams{Uuid: sipUUID, Horizon: &horizon})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("sip: lock: %w", err)
		}
		at := *row.NextRunAt
		sched := Schedule{Frequency: row.Frequency, RunTime: row.RunTime, DayOfWeek: int(row.DayOfWeek), DayOfMonth: int(row.DayOfMonth)}

		in := sipdb.InsertRunParams{
			TenantID: tenantID, SipID: row.ID, ScheduledFor: at, Outcome: RunScheduled, AmountPaise: row.AmountPaise,
			PaymentProvider: row.PaymentProvider, Now: now,
		}
		switch {
		case now.Sub(at) > s.maxLate():
			// Found long after its time (the scheduler was down): never debit late, but leave the trace.
			in.Outcome, in.CompletedAt = RunSkippedLate, &now
		case at.After(now):
			in.ReminderSentAt = &now
		}
		_, err = q.InsertRun(ctx, in)
		created := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("sip: plan run: %w", err)
		}
		next, err := NextRun(sched, at)
		if err != nil {
			return err
		}
		if err := q.AdvanceSIP(ctx, sipdb.AdvanceSIPParams{NextRunAt: &next, Now: now, ID: row.ID}); err != nil {
			return fmt.Errorf("sip: advance: %w", err)
		}
		if !created {
			return nil // planned before: only the move was missing
		}
		runs = 1
		if in.Outcome == RunSkippedLate {
			if lost, err = events.Save(ctx, tx, tenantID, EventFailed, FailedPayload{SIPUUID: sipUUID, CustomerUUID: row.CustomerUuid,
				Metal: row.Metal, AmountPaise: row.AmountPaise, Outcome: RunSkippedLate, ScheduledFor: at.UTC(), FailedAt: now}); err != nil {
				return err
			}
		}
		if in.ReminderSentAt != nil {
			if ref, err = s.Notices.Enqueue(ctx, tx, tenantID, notifydelivery.Request{
				Kind: notify.KindSIPReminder, CustomerUUID: row.CustomerUuid,
				Params: map[string]string{"metal": row.Metal, "paid": notify.Rupees(row.AmountPaise), "date": notify.When(at)}}); err != nil {
				return err
			}
			reminders = 1
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	if reminders > 0 {
		s.publish(ctx, ref)
	}
	if lost.UUID != "" {
		s.publish(ctx, lost)
	}
	return runs, reminders, nil
}

// process moves one run forward as far as it can go without waiting, and returns its outcome. Anything it cannot
// finish now stays in its state and is picked up by the next Tick.
func (s *Service) process(ctx context.Context, tenantID int64, runUUID string) (string, error) {
	var row sipdb.LockRunRow
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		row, err = sipdb.New(tx).LockRun(ctx, runUUID)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil // held by another worker, or gone
	}
	if err != nil {
		return "", fmt.Errorf("sip: load run: %w", err)
	}
	w := work{s: s, tenantID: tenantID, runUUID: runUUID, row: row}
	switch row.Outcome {
	case RunScheduled:
		return w.start(ctx)
	case RunCharging:
		return w.collect(ctx, nil)
	case RunRefunding:
		return w.refund(ctx)
	}
	// Already finished, by another worker since the scan found it: that worker counted and announced it.
	return "", nil
}

// work is one run on its way through the states.
type work struct {
	s        *Service
	tenantID int64
	runUUID  string
	row      sipdb.LockRunRow
}

// move is the compare-and-set of the run state. It reports false when another worker moved the run first.
func (w *work) move(ctx context.Context, tx pgx.Tx, from, to string, step int32, reset bool, reason, paymentID *string, txnID *int64, done bool) (bool, error) {
	now := w.s.now()
	p := sipdb.MoveRunParams{
		ToOutcome: to, AttemptStep: step, ResetAttempts: reset, FailureReason: reason, ProviderPaymentID: paymentID, TransactionID: txnID,
		Now: now, ID: w.row.ID, FromOutcome: from,
	}
	if done {
		p.CompletedAt = &now
	}
	n, err := sipdb.New(tx).MoveRun(ctx, p)
	if err != nil {
		return false, fmt.Errorf("sip: move run: %w", err)
	}
	return n == 1, nil
}

// settle moves the run to a final state that is not a debit and not a strike.
func (w *work) settle(ctx context.Context, to string) (string, error) {
	var (
		moved bool
		refs  []events.Ref
	)
	err := w.s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		moved, err = w.move(ctx, tx, RunScheduled, to, 0, false, nil, nil, nil, true)
		if err != nil || !moved || (to != RunSkippedMarket && to != RunSkippedLate) {
			return err
		}
		ref, err := w.failedEvent(ctx, tx, to)
		refs = append(refs, ref)
		return err
	})
	if err != nil || !moved {
		return "", err
	}
	w.s.publish(ctx, refs...)
	return to, nil
}

// failedEvent saves sip.failed for a run that this transaction gives up.
func (w *work) failedEvent(ctx context.Context, tx pgx.Tx, outcome string) (events.Ref, error) {
	return events.Save(ctx, tx, w.tenantID, EventFailed, FailedPayload{SIPUUID: w.row.SipUuid, CustomerUUID: w.row.CustomerUuid,
		Metal: w.row.Metal, AmountPaise: w.row.AmountPaise, Outcome: outcome, ScheduledFor: w.row.ScheduledFor.UTC(), FailedAt: w.s.now()})
}

// defer records a try that could not go on (no usable rate, market state unknown) and leaves the run for the next
// Tick. Runs that stay blocked past MaxLate end as skipped_market.
func (w *work) deferTry(ctx context.Context) error {
	return w.s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := w.move(ctx, tx, RunScheduled, RunScheduled, 1, false, nil, nil, nil, false)
		return err
	})
}

// start decides whether a planned run may debit, and takes the compare-and-set that makes this worker the one
// that asks the provider.
func (w *work) start(ctx context.Context) (string, error) {
	s, row, now := w.s, w.row, w.s.now()
	if row.SipStatus != StatusActive {
		return w.settle(ctx, RunSkippedInactive)
	}
	if row.ScheduledFor.After(now) {
		return RunScheduled, nil // not due yet
	}
	if now.Sub(row.ScheduledFor) > s.maxLate() {
		if row.Attempts > 0 {
			return w.settle(ctx, RunSkippedMarket) // it tried and the market never let it through
		}
		return w.settle(ctx, RunSkippedLate)
	}

	q, err := s.Prices.CreateQuote(ctx, pricing.QuoteRequest{
		CustomerUUID: row.CustomerUuid, Metal: pricing.Metal(row.Metal), AmountPaise: row.AmountPaise})
	switch {
	case err == nil:
	case errors.Is(err, pricing.ErrMarketClosed), errors.Is(err, pricing.ErrStaleRate), errors.Is(err, pricing.ErrRatesUnavailable):
		// Not the customer's fault and not a strike: wait for a usable rate.
		return RunScheduled, w.deferTry(ctx)
	case errors.Is(err, pricing.ErrBelowMinimum), errors.Is(err, pricing.ErrKYCRequired), errors.Is(err, pricing.ErrOverLimit),
		errors.Is(err, pricing.ErrOverOrderLimit),
		errors.Is(err, pricing.ErrTooSmall), errors.Is(err, pricing.ErrTooLarge), errors.Is(err, pricing.ErrNoSettings),
		errors.Is(err, pricing.ErrCustomerNotFound), errors.Is(err, pricing.ErrBadRequest), errors.Is(err, pricing.ErrBadSettings):
		return w.fail(ctx, RunScheduled, reasonPricing)
	default:
		return "", fmt.Errorf("sip: quote: %w", err)
	}

	// A fixed price tenant sells every day at its own price and carries the rate risk itself: it does not debit
	// on market holidays. A dynamic tenant is held back by the vendor rate (ErrMarketClosed above).
	if q.Breakdown.Mode == pricing.Fixed {
		holiday, known, err := s.Calendar.IsHoliday(ctx, row.ScheduledFor)
		if err != nil {
			return "", fmt.Errorf("sip: calendar: %w", err)
		}
		if !known {
			return RunScheduled, w.deferTry(ctx)
		}
		if holiday {
			return w.settle(ctx, RunSkippedHoliday)
		}
	}

	var moved bool
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		// The waits for the market so far are not charge attempts: the credit retries start from zero.
		moved, err = w.move(ctx, tx, RunScheduled, RunCharging, 0, true, nil, nil, nil, false)
		return err
	})
	if err != nil || !moved {
		return "", err
	}
	w.row.Attempts = 0
	return w.collect(ctx, &q)
}

// collect asks the provider for the money, then credits the metal. The provider call repeats under the run's key, so
// it is safe after a crash and doubles as the poll of a pending debit.
func (w *work) collect(ctx context.Context, q *pricing.Quote) (string, error) {
	s, row := w.s, w.row
	if row.PaymentProvider == nil || row.ProviderMandateRef == nil {
		return "", fmt.Errorf("sip: run %s has no provider or mandate", w.runUUID)
	}
	col, err := s.Collectors.Get(*row.PaymentProvider)
	if err != nil {
		return "", err
	}
	res, err := col.Charge(ctx, ChargeRequest{Key: w.runUUID, MandateRef: *row.ProviderMandateRef, AmountPaise: row.AmountPaise})
	if err != nil {
		return "", fmt.Errorf("sip: charge: %w", err)
	}
	switch res.Status {
	case ChargePending:
		return RunCharging, nil
	case ChargeFailed:
		return w.fail(ctx, RunCharging, cleanCode(res.FailureCode))
	case ChargeSucceeded:
		if res.ProviderPaymentID == "" {
			return "", fmt.Errorf("sip: provider %s reported a collected debit without a payment id", col.Name())
		}
	default:
		return "", fmt.Errorf("sip: provider %s answered %q", col.Name(), res.Status)
	}

	// The money is in. Price again if the first quote is gone or this is a resumed run: the server decides the price
	// at the moment of the purchase.
	now := s.now()
	if q == nil || q.Expired(now) {
		nq, err := s.Prices.CreateQuote(ctx, pricing.QuoteRequest{
			CustomerUUID: row.CustomerUuid, Metal: pricing.Metal(row.Metal), AmountPaise: row.AmountPaise})
		if err != nil {
			return w.creditFailed(ctx, res.ProviderPaymentID, err)
		}
		q = &nq
	}
	out, err := w.credit(ctx, *q, res.ProviderPaymentID)
	if err != nil {
		return w.creditFailed(ctx, res.ProviderPaymentID, err)
	}
	return out, nil
}

// creditFailed handles money that was collected but could not be turned into metal. A cause that may pass (rates
// down, database trouble) is retried on the next Tick, up to MaxChargeAttempts; after that the money goes back.
func (w *work) creditFailed(ctx context.Context, paymentID string, cause error) (string, error) {
	retryable := errors.Is(cause, pricing.ErrMarketClosed) || errors.Is(cause, pricing.ErrStaleRate) ||
		errors.Is(cause, pricing.ErrRatesUnavailable) || (!pricing.IsClientError(cause) && !errors.Is(cause, ledger.ErrBadPosting) &&
		!errors.Is(cause, ledger.ErrKeyConflict))
	if retryable && int(w.row.Attempts) < w.s.maxChargeAttempts() {
		_ = w.s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			_, err := w.move(ctx, tx, RunCharging, RunCharging, 1, false, nil, &paymentID, nil, false)
			return err
		})
		return "", fmt.Errorf("sip: credit after collecting: %w", cause)
	}
	w.s.Log.ErrorContext(ctx, "ALERT sip debit collected but not credited, refunding", "run", w.runUUID, "error", cause)
	reason := ReasonFulfilmentFailed
	var moved bool
	err := w.s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		moved, err = w.move(ctx, tx, RunCharging, RunRefunding, 0, false, &reason, &paymentID, nil, false)
		return err
	})
	if err != nil || !moved {
		return "", err
	}
	w.row.ProviderPaymentID = &paymentID
	return w.refund(ctx)
}

// refund gives collected money back, then records the debit as failed.
func (w *work) refund(ctx context.Context) (string, error) {
	row := w.row
	if row.PaymentProvider == nil || row.ProviderPaymentID == nil {
		return "", fmt.Errorf("sip: run %s cannot be refunded: no payment recorded", w.runUUID)
	}
	col, err := w.s.Collectors.Get(*row.PaymentProvider)
	if err != nil {
		return "", err
	}
	if err := col.Refund(ctx, RefundRequest{Key: w.runUUID + ":refund", ProviderPaymentID: *row.ProviderPaymentID, AmountPaise: row.AmountPaise}); err != nil {
		telemetry.PaymentRefund(ctx, telemetry.RefundFailed) // every failed try: the money is still held
		return "", fmt.Errorf("sip: refund: %w", err)
	}
	out, err := w.fail(ctx, RunRefunding, ReasonFulfilmentFailed)
	if err == nil && out != "" { // this worker recorded it
		telemetry.PaymentRefund(ctx, telemetry.RefundDone)
	}
	return out, err
}

// credit writes the ledger entry and closes the run in one transaction.
func (w *work) credit(ctx context.Context, q pricing.Quote, paymentID string) (string, error) {
	s, row := w.s, w.row
	var (
		out   string
		ref   events.Ref
		done  events.Ref // sip.executed
		saved bool       // this worker wrote the success: only then is there an event to publish
	)
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		qq := sipdb.New(tx)
		cur, err := qq.LockRun(ctx, w.runUUID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // another worker has it
		}
		if err != nil {
			return fmt.Errorf("sip: lock run: %w", err)
		}
		if cur.Outcome != RunCharging {
			return nil // finished by another worker: it counts and announces its own result
		}
		quoteID, err := qq.GetQuoteForRun(ctx, sipdb.GetQuoteForRunParams{Uuid: q.UUID, CustomerID: row.CustomerID})
		if err != nil {
			return fmt.Errorf("sip: quote id: %w", err)
		}
		now := s.now()
		posted, err := ledger.Post(ctx, tx, ledger.Posting{
			CustomerID: row.CustomerID, Metal: row.Metal, Type: ledger.TypeSIPBuy, PaymentMode: "online", QuoteID: quoteID,
			QuantityMg: q.QuantityMg, ValuePaise: q.AmountPaise, PaidPaise: row.AmountPaise, RatePaiseG: q.Breakdown.FinalRatePaiseG,
			IP: s.systemIP(), IdempotencyKey: "sip_run:" + w.runUUID, Now: now,
			Note: "SIP debit planned for " + row.ScheduledFor.In(IST).Format("2006-01-02 15:04") + " IST",
		})
		if err != nil {
			return err
		}
		if err := qq.InsertSIPPayment(ctx, sipdb.InsertSIPPaymentParams{
			TenantID: w.tenantID, TransactionID: posted.TransactionID, Provider: *row.PaymentProvider,
			ProviderPaymentID: &paymentID, Status: "captured", AmountPaise: row.AmountPaise, Now: now}); err != nil {
			return fmt.Errorf("sip: record payment: %w", err)
		}
		moved, err := w.move(ctx, tx, RunCharging, RunSuccess, 0, false, nil, &paymentID, &posted.TransactionID, true)
		if err != nil {
			return err
		}
		if !moved {
			return errors.New("sip: run moved while it was locked")
		}
		if err := qq.ResetFailedDebits(ctx, sipdb.ResetFailedDebitsParams{Now: now, ID: row.SipID}); err != nil {
			return fmt.Errorf("sip: reset failures: %w", err)
		}
		if ref, err = s.Notices.Enqueue(ctx, tx, w.tenantID, notifydelivery.Request{
			Kind: notify.KindSIPExecuted, Reference: posted.TransactionUUID}); err != nil {
			return err
		}
		if done, err = events.Save(ctx, tx, w.tenantID, EventExecuted, ExecutedPayload{TransactionUUID: posted.TransactionUUID,
			SIPUUID: row.SipUuid, CustomerUUID: row.CustomerUuid, Metal: row.Metal, QuantityMg: q.QuantityMg,
			AmountPaise: row.AmountPaise, ExecutedAt: now}); err != nil {
			return err
		}
		out, saved = RunSuccess, true
		return audit.Append(ctx, tx, w.tenantID, now, audit.Entry{
			ActorType: "system", Action: "sip_debit_succeeded", Entity: "sip_run", EntityID: row.ID,
			Detail: map[string]any{"sip": row.SipUuid, "run": w.runUUID, "transaction": posted.TransactionUUID,
				"amount_paise": row.AmountPaise, "quantity_mg": q.QuantityMg},
		})
	})
	if err != nil {
		return "", err
	}
	if saved {
		s.publish(ctx, ref, done)
	}
	return out, nil
}

// fail closes the run as failed and raises the events. A debit that was refused counts as a strike, and the third one
// cancels the SIP. Money we collected, could not credit and gave back is our own failure: no strike.
func (w *work) fail(ctx context.Context, from, reason string) (string, error) {
	s, row := w.s, w.row
	var (
		refs []events.Ref
		done bool
	)
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		moved, err := w.move(ctx, tx, from, RunFailed, 0, false, &reason, nil, nil, true)
		if err != nil || !moved {
			return err
		}
		done = true
		now := s.now()
		detail := map[string]any{"sip": row.SipUuid, "run": w.runUUID, "reason": reason, "cancelled": false}
		cancelled := false
		if reason != ReasonFulfilmentFailed {
			st, err := sipdb.New(tx).RecordFailedDebit(ctx, sipdb.RecordFailedDebitParams{
				MaxFailures: int32(s.maxFailures()), Now: now, ID: row.SipID})
			if err != nil {
				return fmt.Errorf("sip: record failure: %w", err)
			}
			cancelled = st.Status == StatusCancelled
			detail["failure_count"], detail["cancelled"] = st.FailureCount, cancelled
		}
		ref, err := s.Notices.Enqueue(ctx, tx, w.tenantID, notifydelivery.Request{
			Kind: notify.KindSIPFailed, CustomerUUID: row.CustomerUuid,
			Params: map[string]string{"metal": row.Metal, "paid": notify.Rupees(row.AmountPaise),
				"date": notify.When(row.ScheduledFor), "reason": failureText(reason)}})
		if err != nil {
			return err
		}
		refs = append(refs, ref)
		lost, err := w.failedEvent(ctx, tx, RunFailed)
		if err != nil {
			return err
		}
		refs = append(refs, lost)
		if cancelled {
			ref, err := s.Notices.Enqueue(ctx, tx, w.tenantID, notifydelivery.Request{
				Kind: notify.KindSIPCancelled, CustomerUUID: row.CustomerUuid,
				Params: map[string]string{"metal": row.Metal, "paid": notify.Rupees(row.AmountPaise), "reason": cancelText(CancelFailedDebits)}})
			if err != nil {
				return err
			}
			refs = append(refs, ref)
		}
		return audit.Append(ctx, tx, w.tenantID, now, audit.Entry{
			ActorType: "system", Action: "sip_debit_failed", Entity: "sip_run", EntityID: row.ID,
			Detail: detail,
		})
	})
	if err != nil || !done {
		return "", err
	}
	s.publish(ctx, refs...)
	return RunFailed, nil
}
