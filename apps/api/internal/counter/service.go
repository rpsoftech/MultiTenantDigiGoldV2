// Package counter implements counter credits: a staff member credits gold or silver to a customer who paid at the
// shop counter. The customer confirms with a one time code sent to their phone, an optional counter discount is
// applied, and one ledger entry is written.
//
// The metal quantity always comes from a rate quote the server locked through the pricing package. The request
// body never carries a price or a quantity.
package counter

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notifydelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/otpdelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/otpgate"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sqlq"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

//go:embed queries/*.sql
var queryFS embed.FS

var queries = sqlq.Load(queryFS, "queries")

// Request states, matching the check constraint on counter_credit_requests.
const (
	StatusPending   = "pending"
	StatusConfirmed = "confirmed"
	StatusCancelled = "cancelled"
	StatusExpired   = "expired"
)

// Errors returned by the service.
var (
	ErrNotFound         = errors.New("counter: credit request not found")
	ErrCustomerNotFound = errors.New("counter: customer not found")
	ErrBadRequest       = errors.New("counter: invalid request")
	ErrKeyConflict      = errors.New("counter: idempotency key was used for a different request")
	ErrNotPending       = errors.New("counter: request is no longer pending")
	ErrInvalidOTP       = errors.New("counter: wrong code")
	ErrOTPExpired       = errors.New("counter: code expired")
	ErrOTPLocked        = errors.New("counter: too many wrong codes")
	ErrSendFailed       = errors.New("counter: could not send the code")
	ErrDailyCashLimit   = errors.New("counter: daily cash limit reached")
)

// Quoter locks prices. *pricing.Service implements it.
type Quoter interface {
	CreateQuote(ctx context.Context, req pricing.QuoteRequest) (pricing.Quote, error)
}

// Service runs counter credits. Every method needs the tenant in its context (db.WithTenantID).
type Service struct {
	DB     *db.Pool
	Quotes Quoter
	// Notify queues receipts for delivery by the event consumer. One time codes go through OTP, not through it.
	Notify *notifydelivery.Notifier
	// OTP queues the delivery of confirmation codes.
	OTP *otpdelivery.Dispatcher
	// Secret keys the code hash. It must be at least 32 bytes.
	Secret []byte
	Log    *slog.Logger
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
	// OTPTTL caps how long a code lives. It never outlives the rate lock. Zero means five minutes.
	OTPTTL time.Duration
	// MaxAttempts is the number of wrong codes tolerated. Zero means five.
	MaxAttempts int16
	// DailyCashLimitPaise is the most cash one customer may hand over at the counter in one Indian day (IST).
	// The total must stay below it. Zero means DefaultDailyCashLimitPaise.
	DailyCashLimitPaise int64
}

// DefaultDailyCashLimitPaise is Rs 2,00,000. Section 269ST of the Income-tax Act bars receiving Rs 2 lakh or more
// in cash from one person in a day, so a customer's cash credits per IST day must stay below this amount.
const DefaultDailyCashLimitPaise int64 = 20_000_000

func (s *Service) cashLimit() int64 {
	if s.DailyCashLimitPaise > 0 {
		return s.DailyCashLimitPaise
	}
	return DefaultDailyCashLimitPaise
}

func (s *Service) maxAttempts() int16 {
	if s.MaxAttempts > 0 {
		return s.MaxAttempts
	}
	return otpgate.DefaultMaxAttempts
}

// New checks the collaborators and returns a service.
func New(pool *db.Pool, quotes Quoter, notifier *notifydelivery.Notifier, otp *otpdelivery.Dispatcher, secret []byte, log *slog.Logger) (*Service, error) {
	if pool == nil || quotes == nil || notifier == nil || otp == nil || log == nil {
		return nil, errors.New("counter: pool, quoter, notifier, otp dispatcher and logger are required")
	}
	if len(secret) < 32 {
		return nil, errors.New("counter: secret must be at least 32 bytes")
	}
	return &Service{DB: pool, Quotes: quotes, Notify: notifier, OTP: otp, Secret: secret, Log: log}, nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) otpTTL() time.Duration {
	if s.OTPTTL > 0 {
		return s.OTPTTL
	}
	return 5 * time.Minute
}

func scope(requestUUID string) string { return "counter_credit:" + requestUUID }

// CreateInput is what staff supply. Prices and quantities are never taken from the caller.
type CreateInput struct {
	CustomerUUID  string
	Metal         string
	AmountPaise   int64 // value of the metal to credit at the shop price, GST included
	DiscountPaise int64 // given off at the counter; the customer pays AmountPaise - DiscountPaise
	Key           string
}

const maxAmountPaise = 1_000_000_000_000

func (in CreateInput) validate() error {
	switch {
	case in.Key == "":
		return fmt.Errorf("%w: idempotency key", ErrBadRequest)
	case !txhttp.ValidUUID(in.CustomerUUID):
		return fmt.Errorf("%w: customer", ErrBadRequest)
	case in.Metal != "gold" && in.Metal != "silver":
		return fmt.Errorf("%w: metal", ErrBadRequest)
	case in.AmountPaise <= 0 || in.AmountPaise > maxAmountPaise:
		return fmt.Errorf("%w: amount_paise", ErrBadRequest)
	case in.DiscountPaise < 0 || in.DiscountPaise >= in.AmountPaise:
		return fmt.Errorf("%w: discount_paise must be at least 0 and below the amount", ErrBadRequest)
	}
	return nil
}

// Credit is a counter credit request as the API shows it.
type Credit struct {
	UUID            string
	Status          string
	CustomerUUID    string
	Metal           string
	AmountPaise     int64
	DiscountPaise   int64
	PayablePaise    int64
	QuantityMg      int64
	RatePaiseG      int64
	ExpiresAt       time.Time // when the code and the locked rate stop being usable
	CreatedAt       time.Time
	ConfirmedAt     *time.Time
	TransactionUUID string
	// Replayed is true when an earlier call with the same idempotency key already did the work.
	Replayed bool
	// BalanceMg is the wallet balance after the credit. Set by Confirm only.
	BalanceMg *int64

	// Server side only.
	id         int64
	customerID int64
	phone      string
	otpHash    string
	attempts   int16
	staffID    int64
	quoteID    int64
	key        string
}

// Receipt builds the receipt of a confirmed credit.
func (c Credit) Receipt() (notify.Receipt, bool) {
	if c.Status != StatusConfirmed || c.ConfirmedAt == nil {
		return notify.Receipt{}, false
	}
	r := notify.Receipt{
		Kind: "counter_credit", Reference: c.TransactionUUID, IssuedAt: *c.ConfirmedAt, Metal: c.Metal,
		QuantityMg: c.QuantityMg, RatePaiseG: c.RatePaiseG, ValuePaise: c.AmountPaise, DiscountPaise: c.DiscountPaise,
		PaidPaise: c.PayablePaise,
	}
	if c.BalanceMg != nil {
		r.BalanceMg = *c.BalanceMg
	}
	return r, true
}

func scanCredit(row pgx.Row) (Credit, error) {
	var (
		c    Credit
		txn  *string
		conf *time.Time
	)
	err := row.Scan(&c.id, &c.UUID, &c.CustomerUUID, &c.Metal, &c.AmountPaise, &c.DiscountPaise, &c.Status, &c.otpHash,
		&c.ExpiresAt, &c.attempts, &c.staffID, &c.CreatedAt, &conf, &c.customerID, &c.phone,
		&c.quoteID, &c.QuantityMg, &c.RatePaiseG, new(time.Time), &txn, &c.key)
	if err != nil {
		return Credit{}, err
	}
	c.ConfirmedAt = conf
	if txn != nil {
		c.TransactionUUID = *txn
	}
	c.PayablePaise = c.AmountPaise - c.DiscountPaise
	return c, nil
}

// Create starts a counter credit: it locks the price, stores the request and queues the code for the customer. The
// code is held in Redis and the event that delivers it commits with the request; nothing is sent inside the call.
// Calling it again with the same idempotency key and the same input returns the first request and queues nothing.
func (s *Service) Create(ctx context.Context, p auth.Principal, in CreateInput, ip string) (Credit, error) {
	if err := in.validate(); err != nil {
		return Credit{}, err
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Credit{}, db.ErrNoTenant
	}
	if p.Type != auth.SubjectStaff || p.StaffID <= 0 {
		return Credit{}, auth.ErrForbidden
	}
	in.CustomerUUID = uuid.MustParse(in.CustomerUUID).String()

	// A retry finds the first request and does not lock a new price.
	if c, found, err := s.byKey(ctx, tenantID, in.Key); err != nil {
		return Credit{}, err
	} else if found {
		return replay(c, in)
	}

	var customerID int64
	var phone string
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, queries.Q("GetCustomer"), in.CustomerUUID).Scan(&customerID, &phone)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Credit{}, ErrCustomerNotFound
	}
	if err != nil {
		return Credit{}, fmt.Errorf("counter: load customer: %w", err)
	}

	q, err := s.Quotes.CreateQuote(ctx, pricing.QuoteRequest{
		CustomerUUID: in.CustomerUUID, Metal: pricing.Metal(in.Metal), AmountPaise: in.AmountPaise,
	})
	if err != nil {
		return Credit{}, err
	}
	otp, err := auth.NewOTP()
	if err != nil {
		return Credit{}, err
	}
	now := s.now()
	requestUUID := uuid.NewString()
	expires := now.Add(s.otpTTL())
	if q.ExpiresAt.Before(expires) {
		expires = q.ExpiresAt // the code must not outlive the locked rate
	}

	// The code is held before the transaction, so the event can never outrun it. The request uuid is the challenge id.
	if err := s.OTP.Hold(ctx, otpdelivery.Challenge{ID: requestUUID, Phone: phone, Code: otp, Purpose: notify.PurposeCounterCredit}, expires.Sub(now)); err != nil {
		s.Log.ErrorContext(ctx, "counter credit code hold failed", "error", err)
		return Credit{}, ErrSendFailed
	}
	var (
		created bool
		out     Credit
		ref     events.Ref
	)
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		// Serialize this customer's requests first, then look for the key: a concurrent request with the same key
		// has committed by the time the lock is ours, and must be replayed, not refused by the daily limit.
		if err := s.lockCustomer(ctx, tx, customerID); err != nil {
			return err
		}
		if _, err := scanCredit(tx.QueryRow(ctx, queries.Q("GetCreditByKey"), tenantID, in.Key)); err == nil {
			return nil // replayed below
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("counter: load by key: %w", err)
		}
		// Fail early: confirmed credits today plus requests still waiting for a code.
		if err := s.checkCashLimit(ctx, tx, customerID, now, in.AmountPaise-in.DiscountPaise, true); err != nil {
			return err
		}
		var id int64
		err := tx.QueryRow(ctx, queries.Q("InsertCredit"),
			requestUUID, tenantID, customerID, p.StaffID, in.Metal, in.AmountPaise, in.DiscountPaise, q.UUID,
			auth.HashOTP(s.Secret, tenantID, scope(requestUUID), otp), expires, in.Key, now).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // lost a race with the same key, or the quote vanished: reloaded below
		}
		if err != nil {
			return fmt.Errorf("counter: insert request: %w", err)
		}
		created = true
		if ref, err = s.OTP.Enqueue(ctx, tx, tenantID, notify.PurposeCounterCredit, requestUUID); err != nil {
			return err
		}
		if err := audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "staff", ActorID: p.StaffID, Action: "counter_credit_requested", Entity: "counter_credit_request",
			EntityID: id, IP: ip, Detail: map[string]any{"metal": in.Metal, "amount_paise": in.AmountPaise, "discount_paise": in.DiscountPaise},
		}); err != nil {
			return err
		}
		out, err = scanCredit(tx.QueryRow(ctx, queries.Q("GetCredit"), requestUUID))
		return err
	})
	if err != nil {
		s.OTP.Drop(ctx, requestUUID)
		return Credit{}, err
	}
	if !created {
		s.OTP.Drop(ctx, requestUUID) // nothing will deliver it
		c, found, err := s.byKey(ctx, tenantID, in.Key)
		if err != nil {
			return Credit{}, err
		}
		if !found {
			return Credit{}, fmt.Errorf("counter: request not stored")
		}
		return replay(c, in)
	}

	s.OTP.Publish(ctx, ref)
	return out, nil
}

// replay returns a stored request when the retry matches it, and ErrKeyConflict when it does not.
func replay(c Credit, in CreateInput) (Credit, error) {
	if c.CustomerUUID != in.CustomerUUID || c.Metal != in.Metal || c.AmountPaise != in.AmountPaise || c.DiscountPaise != in.DiscountPaise {
		return Credit{}, ErrKeyConflict
	}
	c.Replayed = true
	return c, nil
}

func (s *Service) byKey(ctx context.Context, tenantID int64, key string) (Credit, bool, error) {
	var c Credit
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		c, err = scanCredit(tx.QueryRow(ctx, queries.Q("GetCreditByKey"), tenantID, key))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Credit{}, false, nil
	}
	if err != nil {
		return Credit{}, false, fmt.Errorf("counter: load by key: %w", err)
	}
	return c, true, nil
}

// Get returns one request.
func (s *Service) Get(ctx context.Context, requestUUID string) (Credit, error) {
	if !txhttp.ValidUUID(requestUUID) {
		return Credit{}, ErrNotFound
	}
	var c Credit
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		c, err = scanCredit(tx.QueryRow(ctx, queries.Q("GetCredit"), requestUUID))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Credit{}, ErrNotFound
	}
	if err != nil {
		return Credit{}, fmt.Errorf("counter: load request: %w", err)
	}
	return c, nil
}

// Confirm checks the customer's code and writes the ledger entry. Confirming a request that is already confirmed
// with the right code returns the first result and writes nothing. A wrong code counts against the attempts and
// the request is cancelled when they run out.
func (s *Service) Confirm(ctx context.Context, p auth.Principal, requestUUID, otp, ip string) (Credit, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Credit{}, db.ErrNoTenant
	}
	if !txhttp.ValidUUID(requestUUID) {
		return Credit{}, ErrNotFound
	}
	if p.Type != auth.SubjectStaff || p.StaffID <= 0 {
		return Credit{}, auth.ErrForbidden
	}
	var (
		out     Credit
		result  error
		posted  ledger.Posted
		receipt notifydelivery.Request
		ref     events.Ref
		done    events.Ref // counter_credit.completed
	)
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.now()
		c, err := scanCredit(tx.QueryRow(ctx, queries.Q("GetCreditForUpdate"), requestUUID))
		if errors.Is(err, pgx.ErrNoRows) {
			result = ErrNotFound
			return nil
		}
		if err != nil {
			return fmt.Errorf("counter: load request: %w", err)
		}
		maxA := s.maxAttempts()
		switch c.Status {
		case StatusCancelled, StatusExpired:
			result = ErrNotPending
			if c.attempts >= maxA {
				result = ErrOTPLocked // closed by too many wrong codes
			}
			return nil
		case StatusConfirmed:
			// Replay of a finished confirmation: the code must still be right, but nothing is counted or written.
			if !auth.EqualHash(c.otpHash, auth.HashOTP(s.Secret, tenantID, scope(c.UUID), otp)) {
				result = ErrInvalidOTP
				return nil
			}
			// A call that waited on the row lock while another confirmed it sees the new row but the joined
			// transaction from before the wait, so its uuid is missing. A fresh read, under the lock we now hold, has it.
			if c, err = scanCredit(tx.QueryRow(ctx, queries.Q("GetCredit"), requestUUID)); err != nil {
				return fmt.Errorf("counter: reload request: %w", err)
			}
			out = c
			out.Replayed = true
			bal, err := ledger.BalanceFor(ctx, tx, c.customerID, c.Metal)
			if err != nil {
				return err
			}
			out.BalanceMg = &bal
			return nil
		}

		verdict := otpgate.Check(s.Secret, tenantID, scope(c.UUID), otp, c.otpHash, c.attempts, maxA, now, c.ExpiresAt)
		switch verdict {
		case otpgate.Locked:
			result = ErrOTPLocked
			return s.finish(ctx, tx, tenantID, now, p, c, StatusCancelled, "counter_credit_locked", ip)
		case otpgate.Expired:
			result = ErrOTPExpired
			return s.finish(ctx, tx, tenantID, now, p, c, StatusExpired, "counter_credit_expired", ip)
		case otpgate.Wrong:
			result = ErrInvalidOTP
			status := StatusPending
			if otpgate.Exhausted(c.attempts, maxA) {
				status, result = StatusCancelled, ErrOTPLocked // this was the last try: the request is closed
			}
			if _, err := tx.Exec(ctx, queries.Q("CountCreditAttempt"), c.id, c.attempts+1, status); err != nil {
				return fmt.Errorf("counter: count attempt: %w", err)
			}
			return audit.Append(ctx, tx, tenantID, now, audit.Entry{
				ActorType: "staff", ActorID: p.StaffID, Action: "counter_credit_wrong_code",
				Entity: "counter_credit_request", EntityID: c.id, IP: ip, Detail: map[string]any{"attempts": c.attempts + 1},
			})
		}

		// The cash limit is decided under a lock on the customer, so two confirmations cannot both slip under it.
		if err := s.checkCashLimit(ctx, tx, c.customerID, now, c.PayablePaise, false); err != nil {
			if errors.Is(err, ErrDailyCashLimit) {
				result = err
				return nil
			}
			return err
		}
		posted, err = ledger.Post(ctx, tx, ledger.Posting{
			CustomerID: c.customerID, StaffID: p.StaffID, Metal: c.Metal, Type: ledger.TypeBuyCounter, PaymentMode: "counter",
			QuoteID: c.quoteID, QuantityMg: c.QuantityMg, ValuePaise: c.AmountPaise, PaidPaise: c.PayablePaise,
			DiscountPaise: c.DiscountPaise, RatePaiseG: c.RatePaiseG, IP: ip, IdempotencyKey: "counter_credit:" + c.UUID,
			Note: fmt.Sprintf("Counter credit confirmed by customer code on %s", now.Format(time.RFC3339)), Now: now,
		})
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, queries.Q("ConfirmCredit"), c.id, posted.TransactionID, now); err != nil {
			return fmt.Errorf("counter: confirm request: %w", err)
		}
		if err := audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "staff", ActorID: p.StaffID, Action: "counter_credit_confirmed", Entity: "counter_credit_request",
			EntityID: c.id, IP: ip,
			Detail: map[string]any{"transaction": posted.TransactionUUID, "quantity_mg": c.QuantityMg, "discount_paise": c.DiscountPaise},
		}); err != nil {
			return err
		}
		out = c
		out.Status, out.ConfirmedAt, out.TransactionUUID = StatusConfirmed, &now, posted.TransactionUUID
		out.BalanceMg = &posted.BalanceMg
		// The receipt is an event in this transaction: it exists exactly when the credit does.
		receipt = s.receiptRequest(out)
		if ref, err = s.Notify.Enqueue(ctx, tx, tenantID, receipt); err != nil {
			return err
		}
		done, err = events.Save(ctx, tx, tenantID, EventCompleted, CompletedPayload{TransactionUUID: posted.TransactionUUID,
			CreditUUID: c.UUID, CustomerUUID: c.CustomerUUID, Metal: c.Metal, QuantityMg: c.QuantityMg, AmountPaise: c.AmountPaise,
			CompletedAt: now})
		return err
	})
	if err != nil {
		return Credit{}, err
	}
	if result != nil {
		return Credit{}, result
	}
	if !out.Replayed {
		s.Notify.Publish(ctx, ref, done)
	}
	return out, nil
}

// lockCustomer takes the per customer lock that makes cash limit checks run one after another. It is a NO KEY
// lock, so it does not block the key share lock a wallet or transaction insert takes on the same customer row.
func (s *Service) lockCustomer(ctx context.Context, tx pgx.Tx, customerID int64) error {
	if _, err := tx.Exec(ctx, queries.Q("LockCustomer"), customerID); err != nil {
		return fmt.Errorf("counter: lock customer: %w", err)
	}
	return nil
}

// checkCashLimit refuses a credit that would take the customer's cash for the current IST day to the limit or above.
// It locks the customer row first, so concurrent checks for one customer run one after another.
// withPending also counts requests that still wait for their code.
func (s *Service) checkCashLimit(ctx context.Context, tx pgx.Tx, customerID int64, now time.Time, payable int64, withPending bool) error {
	if err := s.lockCustomer(ctx, tx, customerID); err != nil {
		return err
	}
	var today int64
	if err := tx.QueryRow(ctx, queries.Q("CashToday"), customerID, now, withPending).Scan(&today); err != nil {
		return fmt.Errorf("counter: cash today: %w", err)
	}
	if today+payable >= s.cashLimit() {
		return ErrDailyCashLimit
	}
	return nil
}

// finish moves a pending request to a final status and records why.
func (s *Service) finish(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time, p auth.Principal, c Credit, status, action, ip string) error {
	if _, err := tx.Exec(ctx, queries.Q("SetCreditStatus"), c.id, status); err != nil {
		return fmt.Errorf("counter: set status: %w", err)
	}
	return audit.Append(ctx, tx, tenantID, now, audit.Entry{
		ActorType: "staff", ActorID: p.StaffID, Action: action, Entity: "counter_credit_request", EntityID: c.id, IP: ip,
	})
}

// receiptRequest is the notification of a confirmed credit. The event holds only the transaction uuid: the consumer reads
// the amounts, the balance and the customer from the ledger when it sends.
func (s *Service) receiptRequest(c Credit) notifydelivery.Request {
	return notifydelivery.Request{Kind: notify.KindReceiptCounterCredit, Reference: c.TransactionUUID}
}

// Cancel withdraws a pending request. Cancelling an already cancelled request succeeds.
func (s *Service) Cancel(ctx context.Context, p auth.Principal, requestUUID, ip string) (Credit, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Credit{}, db.ErrNoTenant
	}
	if !txhttp.ValidUUID(requestUUID) {
		return Credit{}, ErrNotFound
	}
	if p.Type != auth.SubjectStaff || p.StaffID <= 0 {
		return Credit{}, auth.ErrForbidden
	}
	var (
		out    Credit
		result error
	)
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		c, err := scanCredit(tx.QueryRow(ctx, queries.Q("GetCreditForUpdate"), requestUUID))
		if errors.Is(err, pgx.ErrNoRows) {
			result = ErrNotFound
			return nil
		}
		if err != nil {
			return fmt.Errorf("counter: load request: %w", err)
		}
		switch c.Status {
		case StatusPending:
			if err := s.finish(ctx, tx, tenantID, s.now(), p, c, StatusCancelled, "counter_credit_cancelled", ip); err != nil {
				return err
			}
			c.Status = StatusCancelled
		case StatusCancelled:
		default:
			result = ErrNotPending
			return nil
		}
		out = c
		return nil
	})
	if err != nil {
		return Credit{}, err
	}
	if result != nil {
		return Credit{}, result
	}
	return out, nil
}
