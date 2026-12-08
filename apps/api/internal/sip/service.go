package sip

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notifydelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sip/sipdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// SIP states, matching sip_status_t.
const (
	StatusActive    = "active"
	StatusPaused    = "paused"
	StatusCancelled = "cancelled"
)

// Why a SIP was cancelled.
const (
	CancelByCustomer    = "customer"
	CancelFailedDebits  = "failed_debits"
	maxAmountPaise      = 1_000_000_000_000
	maxMandateRefLength = 200
)

// Errors returned by the service.
var (
	ErrNotFound    = errors.New("sip: not found")
	ErrBadRequest  = errors.New("sip: invalid request")
	ErrKeyConflict = errors.New("sip: idempotency key was used for a different request")
	ErrBadState    = errors.New("sip: not allowed in the current state")
)

// Quoter locks prices. *pricing.Service implements it.
type Quoter interface {
	CreateQuote(ctx context.Context, req pricing.QuoteRequest) (pricing.Quote, error)
}

// Service manages SIPs for customers and runs the scheduler. Every method needs the tenant in its context
// (db.WithTenantID), except Tick and Run, which look at every tenant and set it themselves.
type Service struct {
	DB         *db.Pool
	Prices     Quoter
	Collectors *Registry
	Calendar   Calendar
	// Notices queues the messages to the customer (reminder, success, failure, cancel) in the same transaction as the
	// change they tell about, and publishes them after the commit. See docs/notifications.md.
	Notices *notifydelivery.Notifier
	Log     *slog.Logger

	// Now is the clock. Nil means time.Now.
	Now func() time.Time
	// ReminderLead is how long before a debit the reminder goes out. Zero means 24 hours.
	ReminderLead time.Duration
	// MaxLate is how late a debit may still run. Older runs are skipped, never debited: the customer was promised a
	// time. Zero means 6 hours.
	MaxLate time.Duration
	// MaxFailures is the number of failed debits in a row that cancels a SIP. Zero means 3.
	MaxFailures int
	// MaxChargeAttempts caps how often the credit step of a collected debit is retried before the money is refunded.
	// Zero means 5.
	MaxChargeAttempts int
	// BatchSize caps the work found by one scan. Zero means 200.
	BatchSize int
	// SystemIP is recorded on transactions the scheduler creates. Empty means 127.0.0.1.
	SystemIP string
}

// New checks the collaborators and returns a service.
func New(pool *db.Pool, prices Quoter, collectors *Registry, cal Calendar, notices *notifydelivery.Notifier, log *slog.Logger) (*Service, error) {
	if pool == nil || prices == nil || collectors == nil || cal == nil || notices == nil || log == nil {
		return nil, errors.New("sip: pool, quoter, collectors, calendar, notifier and logger are required")
	}
	return &Service{DB: pool, Prices: prices, Collectors: collectors, Calendar: cal, Notices: notices, Log: log}, nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) reminderLead() time.Duration {
	if s.ReminderLead > 0 {
		return s.ReminderLead
	}
	return 24 * time.Hour
}

func (s *Service) maxLate() time.Duration {
	if s.MaxLate > 0 {
		return s.MaxLate
	}
	return 6 * time.Hour
}

func (s *Service) maxFailures() int {
	if s.MaxFailures > 0 {
		return s.MaxFailures
	}
	return 3
}

func (s *Service) maxChargeAttempts() int {
	if s.MaxChargeAttempts > 0 {
		return s.MaxChargeAttempts
	}
	return 5
}

func (s *Service) batch() int32 {
	if s.BatchSize > 0 {
		return int32(s.BatchSize)
	}
	return 200
}

func (s *Service) systemIP() string {
	if s.SystemIP != "" {
		return s.SystemIP
	}
	return "127.0.0.1"
}

// SIP is a plan as the API shows it.
type SIP struct {
	UUID         string
	CustomerUUID string
	Metal        string
	AmountPaise  int64
	Schedule     Schedule
	Status       string
	FailureCount int
	NextRunAt    *time.Time
	Provider     string
	CreatedAt    time.Time
	CancelledAt  *time.Time
	CancelReason string
	// Replayed is true when an earlier call with the same idempotency key already created it.
	Replayed bool

	id int64
}

// CreateInput is what a customer supplies. The amount is what is debited each time; the metal bought for it comes
// from the server's price at debit time.
type CreateInput struct {
	Metal       string
	AmountPaise int64
	Schedule    Schedule
	// Provider and MandateRef name the payment provider and the customer's authorised mandate with it. Setting up
	// the mandate is the provider's flow; the SIP only stores the reference.
	Provider   string
	MandateRef string
	Key        string
}

func (in CreateInput) validate() error {
	switch {
	case in.Key == "" || len(in.Key) > 200:
		return fmt.Errorf("%w: idempotency key", ErrBadRequest)
	case in.Metal != "gold" && in.Metal != "silver":
		return fmt.Errorf("%w: metal", ErrBadRequest)
	case in.AmountPaise <= 0 || in.AmountPaise > maxAmountPaise:
		return fmt.Errorf("%w: amount_paise", ErrBadRequest)
	case !providerName.MatchString(in.Provider):
		return fmt.Errorf("%w: provider", ErrBadRequest)
	case in.MandateRef == "" || len(in.MandateRef) > maxMandateRefLength:
		return fmt.Errorf("%w: mandate_ref", ErrBadRequest)
	}
	if err := in.Schedule.Validate(); err != nil {
		return fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	return nil
}

func toSIP(id int64, uuid, customer, metal string, amount int64, freq, runTime string, dow, dom int32, status string,
	failures int16, next *time.Time, provider *string, created time.Time, cancelled *time.Time, reason *string) SIP {
	out := SIP{
		id: id, UUID: uuid, CustomerUUID: customer, Metal: metal, AmountPaise: amount,
		Schedule: Schedule{Frequency: freq, RunTime: runTime, DayOfWeek: int(dow), DayOfMonth: int(dom)},
		Status:   status, FailureCount: int(failures), NextRunAt: next, CreatedAt: created, CancelledAt: cancelled,
	}
	if provider != nil {
		out.Provider = *provider
	}
	if reason != nil {
		out.CancelReason = *reason
	}
	return out
}

func fromGet(r sipdb.GetSIPRow) SIP {
	return toSIP(r.ID, r.Uuid, r.CustomerUuid, r.Metal, r.AmountPaise, r.Frequency, r.RunTime, r.DayOfWeek, r.DayOfMonth,
		r.Status, r.FailureCount, r.NextRunAt, r.PaymentProvider, r.CreatedAt, r.CancelledAt, r.CancelReason)
}

func fromKey(r sipdb.GetSIPByKeyRow) SIP {
	return toSIP(r.ID, r.Uuid, r.CustomerUuid, r.Metal, r.AmountPaise, r.Frequency, r.RunTime, r.DayOfWeek, r.DayOfMonth,
		r.Status, r.FailureCount, r.NextRunAt, r.PaymentProvider, r.CreatedAt, r.CancelledAt, r.CancelReason)
}

func customerOnly(ctx context.Context, p auth.Principal) (int64, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return 0, db.ErrNoTenant
	}
	if p.Type != auth.SubjectCustomer || p.CustomerID <= 0 {
		return 0, auth.ErrForbidden
	}
	return tenantID, nil
}

// Create starts a SIP for the signed in customer. Calling it again with the same idempotency key and the same
// input returns the first SIP and creates nothing.
func (s *Service) Create(ctx context.Context, p auth.Principal, in CreateInput, ip string) (SIP, error) {
	if err := in.validate(); err != nil {
		return SIP{}, err
	}
	tenantID, err := customerOnly(ctx, p)
	if err != nil {
		return SIP{}, err
	}
	if _, err := s.Collectors.Get(in.Provider); err != nil {
		return SIP{}, fmt.Errorf("%w: provider", ErrBadRequest)
	}
	now := s.now()
	next, err := NextRun(in.Schedule, now)
	if err != nil {
		return SIP{}, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}

	var (
		out         SIP
		replayed    bool
		prevMandate string
	)
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := sipdb.New(tx)
		row, err := q.InsertSIP(ctx, sipdb.InsertSIPParams{
			TenantID: tenantID, CustomerID: p.CustomerID, Metal: sipdb.MetalT(in.Metal), AmountPaise: in.AmountPaise,
			Frequency: sipdb.SipFreqT(in.Schedule.Frequency), RunTime: in.Schedule.RunTime,
			DayOfWeek: int4(in.Schedule.DayOfWeek), DayOfMonth: int4(in.Schedule.DayOfMonth), NextRunAt: &next,
			PaymentProvider: &in.Provider, ProviderMandateRef: &in.MandateRef, IdempotencyKey: &in.Key, Now: now,
		})
		if errors.Is(err, pgx.ErrNoRows) {
			replayed = true
			prev, err := q.GetSIPByKey(ctx, sipdb.GetSIPByKeyParams{TenantID: tenantID, IdempotencyKey: &in.Key})
			if err != nil {
				return fmt.Errorf("sip: load by key: %w", err)
			}
			out = fromKey(prev)
			prevMandate = ""
			if prev.ProviderMandateRef != nil {
				prevMandate = *prev.ProviderMandateRef
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("sip: insert: %w", err)
		}
		got, err := q.GetSIP(ctx, row.Uuid)
		if err != nil {
			return fmt.Errorf("sip: load: %w", err)
		}
		out = fromGet(got)
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "customer", ActorID: p.CustomerID, Action: "sip_created", Entity: "sip", EntityID: row.ID, IP: ip,
			Detail: map[string]any{"metal": in.Metal, "amount_paise": in.AmountPaise, "frequency": in.Schedule.Frequency, "provider": in.Provider},
		})
	})
	if err != nil {
		return SIP{}, err
	}
	if replayed {
		if out.CustomerUUID != p.SubjectUUID || out.Metal != in.Metal || out.AmountPaise != in.AmountPaise ||
			out.Schedule != in.Schedule || out.Provider != in.Provider || prevMandate != in.MandateRef {
			return SIP{}, ErrKeyConflict
		}
		out.Replayed = true
	}
	return out, nil
}

func int4(v int) pgtype.Int4 {
	if v == 0 {
		return pgtype.Int4{}
	}
	return pgtype.Int4{Int32: int32(v), Valid: true}
}

// Get returns one SIP of the signed in customer.
func (s *Service) Get(ctx context.Context, p auth.Principal, sipUUID string) (SIP, error) {
	if _, err := customerOnly(ctx, p); err != nil {
		return SIP{}, err
	}
	if !txhttp.ValidUUID(sipUUID) {
		return SIP{}, ErrNotFound
	}
	var out SIP
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		row, err := sipdb.New(tx).GetSIP(ctx, sipUUID)
		if err != nil {
			return err
		}
		out = fromGet(row)
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && out.CustomerUUID != p.SubjectUUID) {
		return SIP{}, ErrNotFound
	}
	return out, err
}

// List returns the SIPs of the signed in customer, newest first.
func (s *Service) List(ctx context.Context, p auth.Principal) ([]SIP, error) {
	if _, err := customerOnly(ctx, p); err != nil {
		return nil, err
	}
	var out []SIP
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := sipdb.New(tx).ListSIPsForCustomer(ctx, p.SubjectUUID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			out = append(out, fromGet(sipdb.GetSIPRow(r)))
		}
		return nil
	})
	return out, err
}

// Pause stops debits until Resume. Pausing a paused SIP succeeds.
func (s *Service) Pause(ctx context.Context, p auth.Principal, sipUUID, ip string) (SIP, error) {
	return s.change(ctx, p, sipUUID, ip, "sip_paused", func(cur SIP, now time.Time) (string, *time.Time, error) {
		switch cur.Status {
		case StatusActive:
			return StatusPaused, nil, nil
		case StatusPaused:
			return "", nil, nil
		}
		return "", nil, ErrBadState
	})
}

// Resume restarts a paused SIP from its next scheduled time. Resuming an active SIP succeeds. A SIP cancelled after
// failed debits is not resumed: the customer starts a new one.
func (s *Service) Resume(ctx context.Context, p auth.Principal, sipUUID, ip string) (SIP, error) {
	return s.change(ctx, p, sipUUID, ip, "sip_resumed", func(cur SIP, now time.Time) (string, *time.Time, error) {
		switch cur.Status {
		case StatusPaused:
			next, err := NextRun(cur.Schedule, now)
			if err != nil {
				return "", nil, err
			}
			return StatusActive, &next, nil
		case StatusActive:
			return "", nil, nil
		}
		return "", nil, ErrBadState
	})
}

// Cancel ends a SIP for good. Cancelling a cancelled SIP succeeds.
func (s *Service) Cancel(ctx context.Context, p auth.Principal, sipUUID, ip string) (SIP, error) {
	return s.change(ctx, p, sipUUID, ip, "sip_cancelled", func(cur SIP, now time.Time) (string, *time.Time, error) {
		if cur.Status == StatusCancelled {
			return "", nil, nil
		}
		return StatusCancelled, nil, nil
	})
}

// change applies a status change under the row lock. decide returns the new status (empty for no change).
func (s *Service) change(ctx context.Context, p auth.Principal, sipUUID, ip, action string,
	decide func(cur SIP, now time.Time) (string, *time.Time, error)) (SIP, error) {
	tenantID, err := customerOnly(ctx, p)
	if err != nil {
		return SIP{}, err
	}
	if !txhttp.ValidUUID(sipUUID) {
		return SIP{}, ErrNotFound
	}
	var (
		out SIP
		ref events.Ref
		pub bool
	)
	now := s.now()
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := sipdb.New(tx)
		if _, err := q.LockSIP(ctx, sipUUID); err != nil {
			return err
		}
		row, err := q.GetSIP(ctx, sipUUID)
		if err != nil {
			return err
		}
		cur := fromGet(row)
		if cur.CustomerUUID != p.SubjectUUID {
			return pgx.ErrNoRows
		}
		status, next, err := decide(cur, now)
		if err != nil {
			return err
		}
		out = cur
		if status == "" {
			return nil
		}
		reason := CancelByCustomer
		if err := q.SetSIPStatus(ctx, sipdb.SetSIPStatusParams{
			Status: sipdb.SipStatusT(status), NextRunAt: next, Now: now, CancelReason: &reason, ID: cur.id,
		}); err != nil {
			return fmt.Errorf("sip: set status: %w", err)
		}
		out.Status = status
		if status == StatusCancelled {
			out.CancelledAt, out.CancelReason = &now, reason
			if ref, err = s.Notices.Enqueue(ctx, tx, tenantID, notifydelivery.Request{
				Kind: notify.KindSIPCancelled, CustomerUUID: cur.CustomerUUID,
				Params: map[string]string{"metal": cur.Metal, "paid": notify.Rupees(cur.AmountPaise), "reason": cancelText(reason)}}); err != nil {
				return err
			}
			pub = true
		}
		if next != nil {
			out.NextRunAt = next
		}
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "customer", ActorID: p.CustomerID, Action: action, Entity: "sip", EntityID: cur.id, IP: ip,
		})
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return SIP{}, ErrNotFound
	}
	if err != nil {
		return SIP{}, err
	}
	if pub {
		s.publish(ctx, ref)
	}
	return out, nil
}

// publish queues saved events after their transaction committed. A failure costs nothing: the recovery job of the
// event consumer republishes open events.
func (s *Service) publish(ctx context.Context, refs ...events.Ref) {
	if len(refs) == 0 {
		return
	}
	for _, r := range refs {
		if r.TenantID <= 0 || r.UUID == "" {
			s.Log.ErrorContext(ctx, "sip: an event without a reference was not published")
			return
		}
	}
	s.Notices.Publish(ctx, refs...) // logged by the bus
}
