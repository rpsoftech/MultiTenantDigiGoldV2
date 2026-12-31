// Package withdrawal implements redemption at the shop counter. A customer asks to redeem metal and gets a one time
// code. At the counter, staff accept the request and enter the code, choose how the customer is paid out (cash,
// coin or an ornament rebate) and the wallet is debited through the ledger with a timestamped note.
//
// A withdrawal is a weight. Nothing here values or pays anything: the shop hands over cash or goods, any amount it
// sets against an order is agreed at the shop, and the platform only records the metal leaving the wallet. Online
// selling does not exist.
package withdrawal

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"log/slog"
	"time"
	"unicode/utf8"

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
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sqlq"
)

//go:embed queries/*.sql
var queryFS embed.FS

var queries = sqlq.Load(queryFS, "queries")

// Request states, matching wd_status_t.
const (
	StatusRequested = "requested"
	StatusAccepted  = "accepted"
	StatusCompleted = "completed"
	StatusRejected  = "rejected"
	StatusExpired   = "expired"
)

// Payout types, matching payout_type_t.
const (
	PayoutCash           = "cash"
	PayoutCoin           = "coin"
	PayoutOrnamentRebate = "ornament_rebate"
)

// Errors returned by the service.
var (
	ErrNotFound            = errors.New("withdrawal: request not found")
	ErrBadRequest          = errors.New("withdrawal: invalid request")
	ErrKeyConflict         = errors.New("withdrawal: idempotency key was used for a different request")
	ErrInsufficientBalance = errors.New("withdrawal: balance is too low")
	ErrNotOpen             = errors.New("withdrawal: request is closed")
	ErrNotAccepted         = errors.New("withdrawal: request has not been accepted yet")
	ErrInvalidOTP          = errors.New("withdrawal: wrong code")
	ErrOTPExpired          = errors.New("withdrawal: request expired")
	ErrOTPLocked           = errors.New("withdrawal: too many wrong codes")
	ErrOnHold              = errors.New("withdrawal: request is on hold for review")
)

// Risk is the fraud check of redemption requests. It is optional: without one nothing is held. fraud.Service
// implements it.
//
// A check never stops a request from being made and never touches the ledger. A hold only stops staff from accepting
// or completing that one request until the tenant has reviewed it; rejecting it stays possible.
type Risk interface {
	// AssessRequest judges a request that was just saved, inside the request's transaction. A failing check must not
	// fail the request: the implementation logs it and returns no error. It returns the events to publish after commit.
	AssessRequest(ctx context.Context, tx pgx.Tx, customerID int64, requestUUID, metal string, quantityMg int64, now time.Time) ([]events.Ref, error)
	// OnHold reports whether the request is held or blocked.
	OnHold(ctx context.Context, tx pgx.Tx, requestUUID string) (bool, error)
	// Undecided reports whether the request still waits for a decision: held, and no flag on it confirmed.
	Undecided(ctx context.Context, tx pgx.Tx, requestUUID string) (bool, error)
	// HeldAmong is OnHold for many requests in one read; a request that is not held is absent.
	HeldAmong(ctx context.Context, tx pgx.Tx, requestUUIDs []string) (map[string]bool, error)
	// Publish announces the events AssessRequest returned, after the commit.
	Publish(ctx context.Context, refs ...events.Ref)
}

// Service runs withdrawals. Every method needs the tenant in its context (db.WithTenantID).
type Service struct {
	DB *db.Pool
	// Notify queues receipts and notices for delivery by the event consumer. One time codes go through OTP, not through
	// it. It is required: a notice that cannot be queued must fail the change, not be left out in silence.
	Notify *notifydelivery.Notifier
	// OTP queues the delivery of the code to the customer's phone.
	OTP *otpdelivery.Dispatcher
	// Secret keys the code hash. It must be at least 32 bytes.
	Secret []byte
	Log    *slog.Logger
	// Risk checks requests for fraud and holds the ones a tenant must review. Nil means no checks.
	Risk Risk
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
	// RequestTTL is how long a request and its code stay valid. Zero means 30 minutes.
	RequestTTL time.Duration
	// MaxAttempts is the number of wrong codes tolerated. Zero means five.
	MaxAttempts int16
}

// New checks the collaborators and returns a service.
func New(pool *db.Pool, notifier *notifydelivery.Notifier, otp *otpdelivery.Dispatcher, secret []byte, log *slog.Logger) (*Service, error) {
	if pool == nil || notifier == nil || otp == nil || log == nil {
		return nil, errors.New("withdrawal: pool, notifier, otp dispatcher and logger are required")
	}
	if len(secret) < 32 {
		return nil, errors.New("withdrawal: secret must be at least 32 bytes")
	}
	return &Service{DB: pool, Notify: notifier, OTP: otp, Secret: secret, Log: log}, nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) ttl() time.Duration {
	if s.RequestTTL > 0 {
		return s.RequestTTL
	}
	return 30 * time.Minute
}

func scope(requestUUID string) string { return "withdrawal:" + requestUUID }

const maxQuantityMg = 10_000_000_000 // 10 tonnes

// Withdrawal is a redemption request as the API shows it.
type Withdrawal struct {
	UUID         string
	Status       string
	CustomerUUID string
	Metal        string
	QuantityMg   int64
	PayoutType   string
	ExpiresAt    time.Time
	CreatedAt    time.Time
	AcceptedAt   *time.Time
	CompletedAt  *time.Time
	// RatePaiseG and ValuePaise are set only on withdrawals completed while the platform still valued them.
	RatePaiseG      *int64
	ValuePaise      *int64
	Note            string
	TransactionUUID string
	// OTP is the plaintext code. It is set only on the response that created the request, and not while it is held.
	OTP string
	// Replayed is true when an earlier call with the same idempotency key already did the work.
	Replayed bool
	// OnHold means the shop is reviewing the request: it cannot be taken at the counter until that is over.
	OnHold bool
	// BalanceMg is the wallet balance after completion. Set by Complete only.
	BalanceMg *int64

	// Server side only.
	id         int64
	customerID int64
	walletID   int64
	phone      string
	otpHash    string
	attempts   int16
	staffID    *int64
}

func scanWithdrawal(row pgx.Row) (Withdrawal, error) {
	var (
		w    Withdrawal
		txn  *string
		note *string
	)
	err := row.Scan(&w.id, &w.UUID, &w.CustomerUUID, &w.Metal, &w.QuantityMg, &w.PayoutType, &w.Status, &w.otpHash,
		&w.ExpiresAt, &w.attempts, &w.staffID, &w.CreatedAt, &w.AcceptedAt, &w.CompletedAt, &w.RatePaiseG, &w.ValuePaise,
		&note, &txn, &w.customerID, &w.phone, &w.walletID, new(*string))
	if err != nil {
		return Withdrawal{}, err
	}
	if txn != nil {
		w.TransactionUUID = *txn
	}
	if note != nil {
		w.Note = *note
	}
	return w, nil
}

// CreateInput is what a customer supplies.
type CreateInput struct {
	Metal      string
	QuantityMg int64
	PayoutType string
	Key        string
}

func (in CreateInput) validate() error {
	switch {
	case in.Key == "":
		return fmt.Errorf("%w: idempotency key", ErrBadRequest)
	case in.Metal != "gold" && in.Metal != "silver":
		return fmt.Errorf("%w: metal", ErrBadRequest)
	case in.QuantityMg <= 0 || in.QuantityMg > maxQuantityMg:
		return fmt.Errorf("%w: quantity_mg", ErrBadRequest)
	case in.PayoutType != PayoutCash && in.PayoutType != PayoutCoin && in.PayoutType != PayoutOrnamentRebate:
		return fmt.Errorf("%w: payout_type", ErrBadRequest)
	}
	return nil
}

// Create records a redemption request for the signed in customer and returns it with the plaintext code, once. A
// request the fraud check holds gets no code, in the answer or by message: lifting the hold issues one.
// The code is hashed in the database. Metal already promised to open requests cannot be requested again, so
// a customer can never have more redemptions open than they own.
// Calling it again with the same idempotency key returns the first request, without the code, and changes nothing.
func (s *Service) Create(ctx context.Context, p auth.Principal, in CreateInput, ip string) (Withdrawal, error) {
	if err := in.validate(); err != nil {
		return Withdrawal{}, err
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Withdrawal{}, db.ErrNoTenant
	}
	if p.Type != auth.SubjectCustomer || p.CustomerID <= 0 {
		return Withdrawal{}, auth.ErrForbidden
	}
	otp, err := auth.NewOTP()
	if err != nil {
		return Withdrawal{}, err
	}
	requestUUID := uuid.NewString()
	var phone string
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var id int64
		return tx.QueryRow(ctx, queries.Q("GetCustomer"), p.CustomerID).Scan(&id, &phone)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Withdrawal{}, auth.ErrForbidden
	}
	if err != nil {
		return Withdrawal{}, fmt.Errorf("withdrawal: load customer: %w", err)
	}
	// The code is held before the transaction, so the event can never outrun it. The request uuid is the challenge
	// id. The customer also gets the code in the response, so when it cannot be held the request goes on without a
	// delivery event: that costs the message, never the withdrawal.
	codeHeld := true
	if err := s.OTP.Hold(ctx, otpdelivery.Challenge{ID: requestUUID, Phone: phone, Code: otp, Purpose: notify.PurposeWithdrawal}, s.ttl()); err != nil {
		codeHeld = false
		s.Log.ErrorContext(ctx, "withdrawal code hold failed, the code is not delivered by message", "error", err)
	}
	var (
		out       Withdrawal
		ref       events.Ref
		queued    bool
		riskEvent []events.Ref
	)
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		riskEvent = nil // a retried transaction starts again
		now := s.now()
		// One lock per customer, taken first, so gold and silver requests of the same customer queue behind each
		// other: the risk check counts the requests of the day across metals and must see the one before it.
		if _, err := tx.Exec(ctx, queries.Q("LockCustomerRequests"), tenantID, p.CustomerID); err != nil {
			return fmt.Errorf("withdrawal: lock customer: %w", err)
		}
		// The wallet lock serialises this customer's requests on one metal: the balance check below cannot race
		// another one.
		walletID, err := ledger.WalletFor(ctx, tx, p.CustomerID, in.Metal)
		if err != nil {
			return err
		}
		if w, err := scanWithdrawal(tx.QueryRow(ctx, queries.Q("GetWithdrawalByKey"), tenantID, in.Key)); err == nil {
			if w.customerID != p.CustomerID || w.Metal != in.Metal || w.QuantityMg != in.QuantityMg || w.PayoutType != in.PayoutType {
				return ErrKeyConflict
			}
			w.Replayed = true
			out = w
			return s.markHeld(ctx, tx, now, &out)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("withdrawal: find by key: %w", err)
		}

		bal, err := ledger.Balance(ctx, tx, walletID)
		if err != nil {
			return err
		}
		var held int64
		if err := tx.QueryRow(ctx, queries.Q("OpenHolds"), walletID, now).Scan(&held); err != nil {
			return fmt.Errorf("withdrawal: open holds: %w", err)
		}
		if bal-held < in.QuantityMg {
			return ErrInsufficientBalance
		}
		var id int64
		if err := tx.QueryRow(ctx, queries.Q("InsertWithdrawal"),
			requestUUID, tenantID, p.CustomerID, walletID, in.QuantityMg, in.PayoutType,
			auth.HashOTP(s.Secret, tenantID, scope(requestUUID), otp), now.Add(s.ttl()), in.Key, now).Scan(&id); err != nil {
			return fmt.Errorf("withdrawal: insert: %w", err)
		}
		if err := audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "customer", ActorID: p.CustomerID, Action: "withdrawal_requested", Entity: "withdrawal_request",
			EntityID: id, IP: ip, Detail: map[string]any{"metal": in.Metal, "quantity_mg": in.QuantityMg, "payout_type": in.PayoutType},
		}); err != nil {
			return err
		}
		out, err = scanWithdrawal(tx.QueryRow(ctx, queries.Q("GetWithdrawal"), requestUUID))
		if err != nil {
			return fmt.Errorf("withdrawal: reload: %w", err)
		}
		out.OTP = otp
		if s.Risk != nil {
			// Flags and holds are written with the request, so they exist exactly when it does.
			if riskEvent, err = s.Risk.AssessRequest(ctx, tx, p.CustomerID, requestUUID, in.Metal, in.QuantityMg, now); err != nil {
				return err
			}
			if err := s.holdForReview(ctx, tx, now, id, &out); err != nil {
				return err
			}
		}
		if codeHeld && !out.OnHold {
			if ref, err = s.OTP.Enqueue(ctx, tx, tenantID, notify.PurposeWithdrawal, requestUUID); err != nil {
				return err
			}
			queued = true
		}
		return nil
	})
	if err != nil {
		if codeHeld {
			s.OTP.Drop(ctx, requestUUID)
		}
		return Withdrawal{}, err
	}
	if s.Risk != nil {
		s.Risk.Publish(ctx, riskEvent...)
	}
	if queued {
		s.OTP.Publish(ctx, ref)
	} else if codeHeld {
		s.OTP.Drop(ctx, requestUUID) // a replay or a held request: nothing will deliver it
	}
	return out, nil
}

// Get returns one request. A customer sees only their own: anyone else's is reported as not found.
func (s *Service) Get(ctx context.Context, p auth.Principal, requestUUID string) (Withdrawal, error) {
	if _, err := uuid.Parse(requestUUID); err != nil {
		return Withdrawal{}, ErrNotFound
	}
	var w Withdrawal
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if w, err = scanWithdrawal(tx.QueryRow(ctx, queries.Q("GetWithdrawal"), requestUUID)); err != nil {
			return err
		}
		return s.markHeld(ctx, tx, s.now(), &w)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Withdrawal{}, ErrNotFound
	}
	if err != nil {
		return Withdrawal{}, fmt.Errorf("withdrawal: load: %w", err)
	}
	if p.Type == auth.SubjectCustomer && w.customerID != p.CustomerID {
		return Withdrawal{}, ErrNotFound
	}
	return w, nil
}

// List returns requests newest first. A customer gets their own; staff get the whole tenant, optionally by status.
func (s *Service) List(ctx context.Context, p auth.Principal, status string, limit int) ([]Withdrawal, error) {
	switch status {
	case "", StatusRequested, StatusAccepted, StatusCompleted, StatusRejected, StatusExpired:
	default:
		return nil, fmt.Errorf("%w: status", ErrBadRequest)
	}
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var customerID int64
	if p.Type == auth.SubjectCustomer {
		customerID = p.CustomerID
	}
	var out []Withdrawal
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, queries.Q("ListWithdrawals"), status, customerID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			w, err := scanWithdrawal(rows)
			if err != nil {
				return err
			}
			out = append(out, w)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		rows.Close()
		all := make([]*Withdrawal, len(out))
		for i := range out {
			all[i] = &out[i]
		}
		return s.markHeld(ctx, tx, s.now(), all...)
	})
	if err != nil {
		return nil, fmt.Errorf("withdrawal: list: %w", err)
	}
	return out, nil
}

// lockOpen loads a request for update and settles an expired one. It returns the request and, when the caller must
// stop, the reason. A nil reason means the request is open (requested or accepted) and unexpired.
func (s *Service) lockOpen(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time, p auth.Principal, requestUUID, ip string, notices *[]events.Ref) (Withdrawal, error, error) {
	w, err := scanWithdrawal(tx.QueryRow(ctx, queries.Q("GetWithdrawalForUpdate"), requestUUID))
	if errors.Is(err, pgx.ErrNoRows) {
		return Withdrawal{}, ErrNotFound, nil
	}
	if err != nil {
		return Withdrawal{}, nil, fmt.Errorf("withdrawal: load: %w", err)
	}
	if w.Status != StatusRequested && w.Status != StatusAccepted {
		return w, ErrNotOpen, nil
	}
	if !now.Before(w.ExpiresAt) {
		if err := s.expireFound(ctx, tx, tenantID, now, p, w, ip, notices); err != nil {
			return w, nil, err
		}
		return w, ErrOTPExpired, nil
	}
	return w, nil, nil
}

func (s *Service) close(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time, p auth.Principal, w Withdrawal, status, action, ip string) error {
	if _, err := tx.Exec(ctx, queries.Q("SetWithdrawalStatus"), w.id, status); err != nil {
		return fmt.Errorf("withdrawal: set status: %w", err)
	}
	return audit.Append(ctx, tx, tenantID, now, audit.Entry{
		ActorType: "staff", ActorID: p.StaffID, Action: action, Entity: "withdrawal_request", EntityID: w.id, IP: ip,
	})
}

// Accept marks the request as taken by the staff member at the counter. Accepting an accepted request succeeds.
func (s *Service) Accept(ctx context.Context, p auth.Principal, requestUUID, ip string) (Withdrawal, error) {
	return s.staffStep(ctx, p, requestUUID, ip, func(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time, w Withdrawal) (Withdrawal, error) {
		if w.Status == StatusAccepted {
			return w, nil
		}
		if err := s.checkHold(ctx, tx, w); err != nil {
			return w, err
		}
		if _, err := tx.Exec(ctx, queries.Q("AcceptWithdrawal"), w.id, p.StaffID, now); err != nil {
			return w, fmt.Errorf("withdrawal: accept: %w", err)
		}
		w.Status, w.AcceptedAt = StatusAccepted, &now
		return w, audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "staff", ActorID: p.StaffID, Action: "withdrawal_accepted", Entity: "withdrawal_request", EntityID: w.id, IP: ip,
		})
	})
}

// Reject turns the request down. The wallet is untouched.
func (s *Service) Reject(ctx context.Context, p auth.Principal, requestUUID, reason, ip string) (Withdrawal, error) {
	return s.staffStep(ctx, p, requestUUID, ip, func(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time, w Withdrawal) (Withdrawal, error) {
		if _, err := tx.Exec(ctx, queries.Q("SetWithdrawalStatus"), w.id, StatusRejected); err != nil {
			return w, fmt.Errorf("withdrawal: reject: %w", err)
		}
		w.Status = StatusRejected
		return w, audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "staff", ActorID: p.StaffID, Action: "withdrawal_rejected", Entity: "withdrawal_request", EntityID: w.id, IP: ip,
			Detail: map[string]any{"reason": truncate(reason, 200)},
		})
	})
}

func (s *Service) staffStep(ctx context.Context, p auth.Principal, requestUUID, ip string,
	step func(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time, w Withdrawal) (Withdrawal, error)) (Withdrawal, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Withdrawal{}, db.ErrNoTenant
	}
	if _, err := uuid.Parse(requestUUID); err != nil {
		return Withdrawal{}, ErrNotFound
	}
	if p.Type != auth.SubjectStaff || p.StaffID <= 0 {
		return Withdrawal{}, auth.ErrForbidden
	}
	var (
		out     Withdrawal
		result  error
		notices []events.Ref
	)
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		notices = nil // a retried transaction starts again
		now := s.now()
		w, reason, err := s.lockOpen(ctx, tx, tenantID, now, p, requestUUID, ip, &notices)
		if err != nil {
			return err
		}
		if reason != nil {
			result = reason
			return nil
		}
		out, err = step(ctx, tx, tenantID, now, w)
		return err
	})
	if err != nil {
		return Withdrawal{}, err
	}
	s.publishNotices(ctx, notices)
	if result != nil {
		return Withdrawal{}, result
	}
	return out, nil
}

// CompleteInput is what staff enter at the counter.
type CompleteInput struct {
	OTP  string
	Note string // free text, for example the coin weight handed over
}

// check locks the request and decides what Complete may do with it: hand back a finished result (replay), refuse,
// or neither, which means the code is right and the wallet may be debited. Wrong codes are counted and the last allowed one closes the request.
func (s *Service) check(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time, p auth.Principal, requestUUID, otp, ip string, notices *[]events.Ref) (w Withdrawal, replay bool, refuse error, err error) {
	w, err = scanWithdrawal(tx.QueryRow(ctx, queries.Q("GetWithdrawalForUpdate"), requestUUID))
	if errors.Is(err, pgx.ErrNoRows) {
		return w, false, ErrNotFound, nil
	}
	if err != nil {
		return w, false, nil, fmt.Errorf("withdrawal: load: %w", err)
	}
	maxA := s.maxAttempts()
	if w.Status == StatusRequested || w.Status == StatusAccepted {
		// A held request is told so before its code is looked at: a wrong code is not counted against it.
		if err := s.checkHold(ctx, tx, w); err != nil {
			if errors.Is(err, ErrOnHold) {
				// A held request can run out too: of review time, or of its own once the flag is confirmed.
				if !now.Before(w.ExpiresAt) {
					return w, false, ErrOTPExpired, s.expireFound(ctx, tx, tenantID, now, p, w, ip, notices)
				}
				return w, false, err, nil
			}
			return w, false, nil, err
		}
	}
	switch w.Status {
	case StatusCompleted:
		if !auth.EqualHash(w.otpHash, auth.HashOTP(s.Secret, tenantID, scope(w.UUID), otp)) {
			return w, false, ErrInvalidOTP, nil
		}
		// A call that waited on the row lock while another completed it sees the new row but the joined transaction
		// from before the wait, so its uuid and note are missing. A fresh read, under the lock we now hold, has both.
		if w, err = scanWithdrawal(tx.QueryRow(ctx, queries.Q("GetWithdrawal"), requestUUID)); err != nil {
			return w, false, nil, fmt.Errorf("withdrawal: reload: %w", err)
		}
		bal, err := ledger.Balance(ctx, tx, w.walletID)
		if err != nil {
			return w, false, nil, err
		}
		w.Replayed, w.BalanceMg = true, &bal
		return w, true, nil, nil
	case StatusRequested:
		return w, false, ErrNotAccepted, nil
	case StatusAccepted:
	default:
		if w.attempts >= maxA {
			return w, false, ErrOTPLocked, nil // closed by too many wrong codes
		}
		return w, false, ErrNotOpen, nil
	}
	switch otpgate.Check(s.Secret, tenantID, scope(w.UUID), otp, w.otpHash, w.attempts, maxA, now, w.ExpiresAt) {
	case otpgate.Locked:
		return w, false, ErrOTPLocked, s.close(ctx, tx, tenantID, now, p, w, StatusRejected, "withdrawal_locked", ip)
	case otpgate.Expired:
		return w, false, ErrOTPExpired, s.close(ctx, tx, tenantID, now, p, w, StatusExpired, "withdrawal_expired", ip)
	case otpgate.Wrong:
		refuse, status := ErrInvalidOTP, w.Status
		if otpgate.Exhausted(w.attempts, maxA) {
			refuse, status = ErrOTPLocked, StatusRejected // that was the last try: the request is closed
		}
		if _, err := tx.Exec(ctx, queries.Q("CountWithdrawalAttempt"), w.id, w.attempts+1, status); err != nil {
			return w, false, nil, fmt.Errorf("withdrawal: count attempt: %w", err)
		}
		return w, false, refuse, audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "staff", ActorID: p.StaffID, Action: "withdrawal_wrong_code", Entity: "withdrawal_request",
			EntityID: w.id, IP: ip, Detail: map[string]any{"attempts": w.attempts + 1},
		})
	}
	return w, false, nil, nil
}

// checkHold returns ErrOnHold while the tenant has a flag on the request that is held or blocked. Only a change of
// that flag by a person lifts it.
func (s *Service) checkHold(ctx context.Context, tx pgx.Tx, w Withdrawal) error {
	if s.Risk == nil {
		return nil
	}
	held, err := s.Risk.OnHold(ctx, tx, w.UUID)
	if err != nil {
		return err
	}
	if held {
		return ErrOnHold
	}
	return nil
}

func (s *Service) maxAttempts() int16 {
	if s.MaxAttempts > 0 {
		return s.MaxAttempts
	}
	return otpgate.DefaultMaxAttempts
}

// Complete checks the customer's code and debits the wallet. The metal leaves the wallet through one negative
// ledger entry with no money on it, and a timestamped note naming the payout. No rate is asked for, so it works
// while the market is closed. Completing a completed request with the right code returns the first result and
// debits nothing.
func (s *Service) Complete(ctx context.Context, p auth.Principal, requestUUID string, in CompleteInput, ip string) (Withdrawal, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Withdrawal{}, db.ErrNoTenant
	}
	if _, err := uuid.Parse(requestUUID); err != nil {
		return Withdrawal{}, ErrNotFound
	}
	if p.Type != auth.SubjectStaff || p.StaffID <= 0 {
		return Withdrawal{}, auth.ErrForbidden
	}

	var (
		out     Withdrawal
		result  error
		ref     events.Ref
		done    events.Ref // withdrawal.completed
		notices []events.Ref
	)
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		out, result, notices = Withdrawal{}, nil, nil // a retried transaction starts again
		now := s.now()
		w, replay, refuse, err := s.check(ctx, tx, tenantID, now, p, requestUUID, in.OTP, ip, &notices)
		if err != nil {
			return err
		}
		if refuse != nil {
			result = refuse // commit: a wrong code stays counted
			return nil
		}
		if replay {
			out = w
			return nil
		}

		note := fmt.Sprintf("Withdrawal of %d mg %s paid out as %s at the counter on %s, staff %s",
			w.QuantityMg, w.Metal, payoutLabel(w.PayoutType), now.Format(time.RFC3339), p.SubjectUUID)
		if in.Note != "" {
			note += ". " + truncate(in.Note, 300)
		}
		posted, err := ledger.Post(ctx, tx, ledger.Posting{
			CustomerID: w.customerID, StaffID: p.StaffID, Metal: w.Metal, Type: ledger.TypeWithdrawal, PaymentMode: "counter",
			QuantityMg: -w.QuantityMg, IP: ip, IdempotencyKey: "withdrawal:" + w.UUID, Note: note, Now: now,
		})
		if errors.Is(err, ledger.ErrInsufficientBalance) {
			result = ErrInsufficientBalance
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, queries.Q("CompleteWithdrawal"), w.id, posted.TransactionID, now, truncate(in.Note, 300)); err != nil {
			return fmt.Errorf("withdrawal: complete: %w", err)
		}
		if err := audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "staff", ActorID: p.StaffID, Action: "withdrawal_completed", Entity: "withdrawal_request", EntityID: w.id, IP: ip,
			Detail: map[string]any{"transaction": posted.TransactionUUID, "payout_type": w.PayoutType, "quantity_mg": w.QuantityMg},
		}); err != nil {
			return err
		}
		out = w
		out.Status, out.CompletedAt, out.TransactionUUID = StatusCompleted, &now, posted.TransactionUUID
		out.BalanceMg, out.Note = &posted.BalanceMg, note
		// The receipt is an event in this transaction: it exists exactly when the withdrawal does.
		if ref, err = s.Notify.Enqueue(ctx, tx, tenantID, s.receiptRequest(out)); err != nil {
			return err
		}
		done, err = events.Save(ctx, tx, tenantID, EventCompleted, CompletedPayload{TransactionUUID: posted.TransactionUUID,
			WithdrawalUUID: w.UUID, CustomerUUID: w.CustomerUUID, Metal: w.Metal, QuantityMg: w.QuantityMg, CompletedAt: now})
		return err
	})
	if err != nil {
		return Withdrawal{}, err
	}
	s.publishNotices(ctx, notices)
	if result != nil {
		return Withdrawal{}, result
	}
	if !out.Replayed {
		s.Notify.Publish(ctx, ref, done)
	}
	return out, nil
}

// receiptRequest is the notification of a completed withdrawal. The event holds only the transaction uuid: the consumer reads
// the amounts, the balance and the customer from the ledger when it sends.
func (s *Service) receiptRequest(w Withdrawal) notifydelivery.Request {
	return notifydelivery.Request{Kind: notify.KindReceiptWithdrawal, Reference: w.TransactionUUID}
}

func payoutLabel(t string) string {
	switch t {
	case PayoutCash:
		return "cash"
	case PayoutCoin:
		return "coin"
	case PayoutOrnamentRebate:
		return "ornament rebate"
	}
	return t
}

// truncate cuts s to at most n bytes without splitting a multi-byte character.
func truncate(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
