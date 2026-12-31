package counter

// Walk-in customers: a customer at the counter who has no account yet. Staff send the phone number and the name, a
// code goes to the phone, and only when staff type the code the customer reads out is the account created. Until then
// nothing is in the database but the delivery event and the audit rows: the name, the number and the hash of the code
// wait in Redis and expire there, so a wrong or unused code leaves no account.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/otpdelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/otpgate"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Customers is what the walk-in flow needs from the module that owns customer accounts. *auth.Service implements it.
type Customers interface {
	// SearchCustomer is the counter's customer search, with its roles, limit and audit entry.
	SearchCustomer(ctx context.Context, p auth.Principal, phone string, m auth.Meta) (auth.CustomerMatch, error)
	// AllowCustomerCode counts one code against the limits of the shop and the number.
	AllowCustomerCode(ctx context.Context, tx pgx.Tx, phone string) error
	// AddCustomer creates the account, or returns the one the number has.
	AddCustomer(ctx context.Context, tx pgx.Tx, phone, first, last string) (auth.AddedCustomer, error)
}

var _ Customers = (*auth.Service)(nil)

// WalkIns adds walk-in customers. It shares the clock, the code settings and the code delivery of counter credits.
type WalkIns struct {
	*Service
	Customers Customers
}

// WalkIn is the answer to either step. Customer is set once there is an account.
type WalkIn struct {
	Customer *auth.CustomerMatch
	// Created is true when this call made the account.
	Created bool
	// RequestUUID and ExpiresAt describe the code that was sent.
	RequestUUID string
	ExpiresAt   time.Time
}

// pendingCustomer is what a code stands for until it is entered.
type pendingCustomer struct {
	Phone     string    `json:"phone"`
	FirstName string    `json:"first_name"`
	LastName  string    `json:"last_name"`
	OTPHash   string    `json:"otp_hash"`
	ExpiresAt time.Time `json:"expires_at"`
}

// The scope keeps the hash of a walk-in code apart from every other use of a code.
func walkInScope(requestUUID string) string { return "counter_customer:" + requestUUID }

func mayAddCustomers(p auth.Principal) bool {
	return p.Type == auth.SubjectStaff && p.StaffID > 0 && (p.Role == auth.RoleOwner || p.Role == auth.RoleCounterStaff)
}

// Request is the first step. A number that has an account is answered like a customer search and nothing else
// happens. For a new number it sends the code and returns the request that the code confirms.
func (w *WalkIns) Request(ctx context.Context, p auth.Principal, phoneIn, first, last string, m auth.Meta) (WalkIn, error) {
	if !mayAddCustomers(p) {
		return WalkIn{}, auth.ErrForbidden
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return WalkIn{}, db.ErrNoTenant
	}
	phone, ok := auth.NormalizePhone(phoneIn)
	if !ok {
		return WalkIn{}, auth.ErrInvalidPhone
	}
	first, last, err := auth.CustomerName(first, last)
	if err != nil {
		return WalkIn{}, err
	}

	// The search comes first and counts like any other, so this route tells nothing that the search limit holds back.
	found, err := w.Customers.SearchCustomer(ctx, p, phone, m)
	if err == nil {
		return WalkIn{Customer: &found}, nil
	}
	if !errors.Is(err, auth.ErrCustomerNotFound) {
		return WalkIn{}, err
	}

	otp, err := auth.NewOTP()
	if err != nil {
		return WalkIn{}, err
	}
	now := w.now()
	id := uuid.NewString()
	ttl := w.otpTTL()
	raw, err := json.Marshal(pendingCustomer{Phone: phone, FirstName: first, LastName: last,
		OTPHash: auth.HashOTP(w.Secret, tenantID, walkInScope(id), otp), ExpiresAt: now.Add(ttl)})
	if err != nil {
		return WalkIn{}, fmt.Errorf("counter: pending customer: %w", err)
	}
	// Both are kept before the transaction, so the event can never outrun them.
	if err := w.OTP.Store.PutPending(ctx, tenantID, id, raw, ttl); err != nil {
		w.Log.ErrorContext(ctx, "walk-in customer hold failed", "error", err)
		return WalkIn{}, ErrSendFailed
	}
	drop := func() {
		w.OTP.Drop(ctx, id)
		if err := w.OTP.Store.DeletePending(context.WithoutCancel(ctx), tenantID, id); err != nil {
			w.Log.WarnContext(ctx, "walk-in request not dropped, it will expire", "error", err)
		}
	}
	if err := w.OTP.Hold(ctx, otpdelivery.Challenge{ID: id, Phone: phone, Code: otp, Purpose: notify.PurposeCounterCustomer}, ttl); err != nil {
		w.Log.ErrorContext(ctx, "walk-in customer code hold failed", "error", err)
		drop()
		return WalkIn{}, ErrSendFailed
	}
	var (
		ref    events.Ref
		result error // returned after the commit, so the audit row of a refusal is kept
	)
	err = w.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		entry := audit.Entry{ActorType: auth.SubjectStaff, ActorID: p.StaffID, Action: "counter_customer_code_requested",
			IP: m.IP, Detail: map[string]any{"request": id}}
		err := w.Customers.AllowCustomerCode(ctx, tx, phone)
		var limited *auth.RateLimitedError
		switch {
		case errors.As(err, &limited):
			result = limited
			entry.Action = "counter_customer_blocked"
		case err != nil:
			return err
		default:
			if ref, err = w.OTP.Enqueue(ctx, tx, tenantID, notify.PurposeCounterCustomer, id); err != nil {
				return err
			}
		}
		return audit.Append(ctx, tx, tenantID, now, entry)
	})
	if err == nil {
		err = result
	}
	if err != nil {
		drop() // nothing will deliver it
		return WalkIn{}, err
	}
	w.OTP.Publish(ctx, ref)
	return WalkIn{RequestUUID: id, ExpiresAt: now.Add(ttl)}, nil
}

// Confirm is the second step: the right code creates the account. A number that got an account in the meantime, for
// example by signing in, is answered with that account unchanged. A code works once; wrong codes count against the
// request and it locks when they run out.
func (w *WalkIns) Confirm(ctx context.Context, p auth.Principal, requestUUID, otp string, m auth.Meta) (WalkIn, error) {
	if !mayAddCustomers(p) {
		return WalkIn{}, auth.ErrForbidden
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return WalkIn{}, db.ErrNoTenant
	}
	if !txhttp.ValidUUID(requestUUID) {
		return WalkIn{}, ErrOTPExpired
	}
	id := uuid.MustParse(requestUUID).String()
	// The entry is per tenant, so another shop finds nothing here.
	raw, tries, found, err := w.OTP.Store.TryPending(ctx, tenantID, id)
	if err != nil {
		return WalkIn{}, err
	}
	if !found {
		return WalkIn{}, ErrOTPExpired
	}
	var pending pendingCustomer
	if err := json.Unmarshal(raw, &pending); err != nil {
		return WalkIn{}, fmt.Errorf("counter: pending customer: %w", err)
	}
	now := w.now()
	maxA := w.maxAttempts()
	before := int16(min(tries-1, int64(maxA))) // tries made before this one
	switch otpgate.Check(w.Secret, tenantID, walkInScope(id), otp, pending.OTPHash, before, maxA, now, pending.ExpiresAt) {
	case otpgate.Locked:
		return WalkIn{}, ErrOTPLocked
	case otpgate.Expired:
		return WalkIn{}, ErrOTPExpired
	case otpgate.Wrong:
		err := w.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			return audit.Append(ctx, tx, tenantID, now, audit.Entry{
				ActorType: auth.SubjectStaff, ActorID: p.StaffID, Action: "counter_customer_wrong_code", IP: m.IP,
				Detail: map[string]any{"request": id, "attempts": before + 1},
			})
		})
		if err != nil {
			return WalkIn{}, err
		}
		if otpgate.Exhausted(before, maxA) {
			return WalkIn{}, ErrOTPLocked // that was the last try
		}
		return WalkIn{}, ErrInvalidOTP
	}

	var added auth.AddedCustomer
	err = w.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if added, err = w.Customers.AddCustomer(ctx, tx, pending.Phone, pending.FirstName, pending.LastName); err != nil {
			return err
		}
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: auth.SubjectStaff, ActorID: p.StaffID, Action: "counter_customer_added", Entity: "customer",
			EntityID: added.ID, IP: m.IP,
			Detail: map[string]any{"customer": added.Match.UUID, "request": id, "created": added.Created},
		})
	})
	if err != nil {
		return WalkIn{}, err
	}
	// The account is committed. A request that outlives this can only return the same account, and expires.
	if err := w.OTP.Store.DeletePending(context.WithoutCancel(ctx), tenantID, id); err != nil {
		w.Log.WarnContext(ctx, "used walk-in request not dropped, it will expire", "error", err)
	}
	return WalkIn{Customer: &added.Match, Created: added.Created}, nil
}
