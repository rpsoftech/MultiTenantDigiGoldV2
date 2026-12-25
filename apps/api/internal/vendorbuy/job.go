// Package vendorbuy buys from the vendor the metal a shop sold at a dynamic price, so the shop carries no rate risk.
//
// Rules this package keeps:
//   - The order is queued by the database, in the transaction of the sale (migration 0028), whichever way the metal
//     was sold. Fixed price sales queue nothing.
//   - The vendor is never called inside a database transaction: claim, call, record.
//   - The idempotency key is built from the sale's uuid and the request never changes, so a repeated call, a crash
//     after the call or two workers give one vendor order.
//   - A sale is never given up on. Anything that can pass (network, stale rate, missing or wrong credential) is
//     retried with a growing wait and raises an alert. Only a refusal of the request itself marks the order failed.
//     The shop's owners are told, and an owner can send it again with the same key (staff.go).
package vendorbuy

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/vendorbuy/vendorbuydb"
)

// Credentials reads the shop's credential at the vendor platform. *tenantconfig.Service is one.
type Credentials interface {
	Resolve(ctx context.Context, kind tenantconfig.Kind) (tenantconfig.Resolved, error)
}

// Service sends the queued orders. BaseURL is the vendor platform of this installation.
type Service struct {
	DB      *db.Pool
	Creds   Credentials // nil means no shop has a credential: orders wait
	BaseURL string
	Log     *slog.Logger
	// Owners finds who is told when an order fails. Nil means nobody is.
	Owners Owners
	// Bus publishes those messages after the commit. Nil leaves them to the event recovery job.
	Bus *events.Bus

	HTTP *http.Client     // nil means a client that follows no redirect
	Now  func() time.Time // nil means time.Now
	// Timeout bounds one vendor call. Zero means 15 seconds.
	Timeout time.Duration
	// Workers is how many orders one Tick sends at once. Zero means 8.
	Workers int
	// Budget is how long one Tick keeps starting orders. The rest wait for the next Tick, so one Tick ends about
	// Budget plus Timeout after it began, however slow the vendor is. Zero means 20 seconds.
	Budget time.Duration
	// Backoff is the wait after try n. Nil means 10s doubling to 15 minutes.
	Backoff func(attempt int) time.Duration
}

// alertAfter is the try from which a waiting order is an alert and, once, an audit row. With the default backoff it is
// a little over two minutes after the sale.
const alertAfter = 5

const (
	lease     = 2 * time.Minute
	batchSize = 100

	defaultWorkers = 8
	defaultBudget  = 20 * time.Second
)

var defaultBackoff = events.ExpBackoff(10*time.Second, 15*time.Minute)

// TickResult counts what one Tick did.
type TickResult struct{ Confirmed, Waiting, Failed int }

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) timeout() time.Duration {
	if s.Timeout > 0 {
		return s.Timeout
	}
	return 15 * time.Second
}

func (s *Service) backoff(n int) time.Duration {
	if s.Backoff != nil {
		return s.Backoff(n)
	}
	return defaultBackoff(n)
}

// Run sends due orders every interval until ctx ends.
func (s *Service) Run(ctx context.Context, interval time.Duration) {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		if _, err := s.Tick(ctx); err != nil && ctx.Err() == nil {
			s.Log.ErrorContext(ctx, "ALERT vendor purchases could not be processed", "error", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick sends the orders that are due now: up to one batch, Workers at a time, taking the shops in turn. One order's
// trouble, or one slow call, does not hold up the others.
func (s *Service) Tick(ctx context.Context) (TickResult, error) {
	var res TickResult
	ctx = db.WithActor(ctx, db.Actor{Kind: db.ActorSystem, Ref: "vendor.orders"})
	var due []vendorbuydb.ListDueOrdersRow
	err := s.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := vendorbuydb.New(tx)
		if err := q.SetVendorOrderScan(ctx); err != nil {
			return err
		}
		var err error
		due, err = q.ListDueOrders(ctx, vendorbuydb.ListDueOrdersParams{Now: s.now(), MaxRows: batchSize})
		return err
	})
	if err != nil {
		return res, fmt.Errorf("vendorbuy: find due orders: %w", err)
	}
	workers, budget := s.Workers, s.Budget
	if workers <= 0 {
		workers = defaultWorkers
	}
	if budget <= 0 {
		budget = defaultBudget
	}
	// Ends the starting of orders only. An order already started is sent and recorded.
	starting, stop := context.WithTimeout(ctx, budget)
	defer stop()
	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)
	slots := make(chan struct{}, workers)
	for _, d := range due {
		select {
		case slots <- struct{}{}:
		case <-starting.Done():
		}
		if starting.Err() != nil {
			break
		}
		wg.Add(1)
		go func() {
			defer func() { <-slots; wg.Done() }()
			var one TickResult
			err := s.send(ctx, d.TenantID, d.Uuid, &one)
			mu.Lock()
			defer mu.Unlock()
			res.Confirmed += one.Confirmed
			res.Waiting += one.Waiting
			res.Failed += one.Failed
			if err != nil {
				errs = append(errs, fmt.Errorf("vendorbuy: order %s: %w", d.Uuid, err))
			}
		}()
	}
	wg.Wait()
	return res, errors.Join(errs...)
}

// send claims one order, calls the vendor outside any transaction and records the answer.
func (s *Service) send(ctx context.Context, tenantID int64, uuid string, res *TickResult) error {
	ctx = db.WithRequestID(db.WithTenantID(ctx, tenantID), "vendor-order:"+uuid)
	now := s.now()
	var o vendorbuydb.ClaimOrderRow
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		o, err = vendorbuydb.New(tx).ClaimOrder(ctx, vendorbuydb.ClaimOrderParams{
			LeaseUntil: now.Add(lease), Now: now, Uuid: uuid, TenantID: tenantID})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil // another worker has it, or it is done
	}
	if err != nil {
		return fmt.Errorf("claim: %w", err)
	}

	answer, callErr := s.call(ctx, o)
	// The outcome is recorded even when the worker is stopping.
	ctx = context.WithoutCancel(ctx)
	now = s.now()
	detail := map[string]any{"order": o.Uuid, "transaction": o.TransactionUuid, "metal": string(o.Metal),
		"quantity_mg": o.QuantityMg, "attempts": o.Attempts}
	action := ""
	// The delay is audited once. The mark is written with the audit row, so a lost write is made up on a later try.
	auditDelay := o.Attempts >= alertAfter && !o.DelayAudited
	var refs []events.Ref
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := vendorbuydb.New(tx)
		var n int64
		var err error
		switch {
		case callErr == nil:
			action = "vendor_order_confirmed"
			detail["vendor_order"], detail["rate_paise_g"], detail["amount_paise"] = answer.ID, answer.RatePaiseG, answer.AmountPaise
			n, err = q.MarkConfirmed(ctx, vendorbuydb.MarkConfirmedParams{VendorRef: answer.ID, RatePaiseG: answer.RatePaiseG,
				AmountPaise: answer.AmountPaise, Now: now, ID: o.ID, TenantID: tenantID})
		case errors.Is(callErr, errRejected):
			action = "vendor_order_failed"
			detail["error"] = clip(callErr.Error())
			n, err = q.MarkFailed(ctx, vendorbuydb.MarkFailedParams{LastError: clip(callErr.Error()),
				LastErrorCode: errorCode(callErr), Now: now, ID: o.ID, TenantID: tenantID})
			if err == nil && n > 0 {
				// Saved with the change, so each time an order fails it is told once.
				refs, err = s.tellOwners(ctx, tx, tenantID, o.Uuid)
			}
		default:
			if auditDelay {
				action = "vendor_order_delayed"
				detail["error"] = clip(callErr.Error())
			}
			n, err = q.MarkRetry(ctx, vendorbuydb.MarkRetryParams{NextAttemptAt: now.Add(s.backoff(int(o.Attempts))),
				LastError: clip(callErr.Error()), LastErrorCode: errorCode(callErr), AuditDelay: auditDelay, Now: now, ID: o.ID, TenantID: tenantID})
		}
		if err != nil || n == 0 || action == "" {
			if n == 0 {
				action = ""
			}
			return err
		}
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "system", Action: action, Entity: "vendor_order", EntityID: o.ID, IP: "127.0.0.1", Detail: detail})
	})
	if err != nil {
		// The lease runs out, the order is claimed again and the same key returns the same vendor order.
		return fmt.Errorf("record: %w", err)
	}
	if s.Bus != nil && len(refs) > 0 {
		_ = s.Bus.Publish(ctx, refs...) // a failure is logged by the bus and the recovery job picks the event up
	}

	log := s.Log.With("order", o.Uuid, "transaction", o.TransactionUuid, "tenant", tenantID, "attempts", o.Attempts)
	switch {
	case callErr == nil:
		res.Confirmed++
	case errors.Is(callErr, errRejected):
		res.Failed++
		log.ErrorContext(ctx, "ALERT vendor purchase failed, the shop is carrying the rate risk of this sale", "error", callErr)
	case o.Attempts >= alertAfter:
		res.Waiting++
		log.ErrorContext(ctx, "ALERT vendor purchase delayed, the shop is carrying the rate risk of this sale",
			"since", o.CreatedAt, "error", callErr)
	default:
		res.Waiting++
		log.WarnContext(ctx, "vendor purchase not done, will retry", "error", callErr)
	}
	return nil
}

// call resolves the shop's credential and places the order. It holds no transaction.
func (s *Service) call(ctx context.Context, o vendorbuydb.ClaimOrderRow) (vendorOrder, error) {
	if s.BaseURL == "" {
		return vendorOrder{}, fmt.Errorf("%w: VENDOR_API_URL is not set", errPlatformNotSet)
	}
	if s.Creds == nil {
		return vendorOrder{}, fmt.Errorf("%w: SECRETS_KEYS is not set, so there are no vendor credentials", errNoCredential)
	}
	r, err := s.Creds.Resolve(ctx, tenantconfig.KindVendor)
	if err != nil {
		return vendorOrder{}, fmt.Errorf("%w: %w", errNoCredential, err)
	}
	return s.placeOrder(ctx, r.Creds["key_id"], r.Creds["secret"], "sale:"+o.TransactionUuid,
		orderRequest{Metal: string(o.Metal), QuantityMg: o.QuantityMg, Reference: o.TransactionUuid})
}
