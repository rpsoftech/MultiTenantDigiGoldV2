package auth

// What the counter needs to add a walk-in customer. The flow lives in the counter module; customer accounts and the
// limits on codes are owned here.

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

// ErrBadName means the name given for a customer cannot be stored. The text names the field, never the value.
var ErrBadName = errors.New("auth: bad name")

// CustomerName cleans and checks the name of a new customer by the rules of the customer profile.
func CustomerName(first, last string) (string, string, error) {
	p, err := CustomerProfile{FirstName: first, LastName: last}.normalize()
	if err != nil {
		return "", "", fmt.Errorf("%w: %w", ErrBadName, err)
	}
	return p.FirstName, p.LastName, nil
}

// AllowCustomerCode counts, in tx, one code sent to a phone number that has no account yet. It returns a
// *RateLimitedError, and counts nothing, when the shop or the number has had too many, or when the last code to the
// number is too recent. The number shares its count with the codes it asks for to sign in. The limit per staff member
// is that of the customer search, which the caller runs first.
func (s *Service) AllowCustomerCode(ctx context.Context, tx pgx.Tx, phone string) error {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	now := s.Now()
	checks := []struct {
		bucket, key string
		max         int
	}{
		{"customer_add_shop", "shop", s.cfg.CustomerAddPerShop},
		{"otp_request_phone", phone, s.cfg.OTPRequestPerPhone},
	}
	for _, c := range checks {
		wait, limited, err := s.limited(ctx, tx, tenantID, now, c.bucket, c.key, c.max)
		if err != nil {
			return err
		}
		if limited {
			return &RateLimitedError{RetryAfter: wait}
		}
	}
	// limited holds the lock of the number, so two requests cannot both pass the cooldown.
	recent, err := authdb.New(tx).CountRateEvents(ctx, authdb.CountRateEventsParams{
		TenantID: tenantID, Bucket: "otp_request_phone", Key: phone, Since: now.Add(-s.cfg.OTPResendCooldown)})
	if err != nil {
		return fmt.Errorf("auth: count events: %w", err)
	}
	if recent.N > 0 {
		if wait := recent.Oldest.Add(s.cfg.OTPResendCooldown).Sub(now); wait > 0 {
			return &RateLimitedError{RetryAfter: wait}
		}
	}
	for _, c := range checks {
		if err := s.addEvent(ctx, tx, tenantID, now, c.bucket, c.key); err != nil {
			return err
		}
	}
	return nil
}

// AddedCustomer is the account that holds a phone number after AddCustomer.
type AddedCustomer struct {
	Match CustomerMatch
	ID    int64 // internal, for the audit row
	// Created is false when the number had an account already.
	Created bool
}

// AddCustomer creates, in tx, the account of a customer who proved at the counter that the phone number is theirs.
// When the number has an account already it returns that one and changes nothing, not even the name. The phone and
// the name are already normalised (NormalizePhone, CustomerName). Signing in with the number opens this account.
func (s *Service) AddCustomer(ctx context.Context, tx pgx.Tx, phone, first, last string) (AddedCustomer, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return AddedCustomer{}, db.ErrNoTenant
	}
	q := authdb.New(tx)
	// The unique key decides between two adds at once: the second one waits for the first and inserts nothing.
	_, err := q.InsertWalkInCustomer(ctx, authdb.InsertWalkInCustomerParams{TenantID: tenantID, Phone: phone, FirstName: first, LastName: last})
	created := err == nil
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return AddedCustomer{}, fmt.Errorf("auth: add customer: %w", err)
	}
	c, err := q.FindCustomerByPhone(ctx, authdb.FindCustomerByPhoneParams{TenantID: tenantID, Phone: phone})
	if err != nil {
		return AddedCustomer{}, fmt.Errorf("auth: find customer: %w", err)
	}
	return AddedCustomer{Match: matchOfCustomer(c), ID: c.ID, Created: created}, nil
}

func matchOfCustomer(c authdb.FindCustomerByPhoneRow) CustomerMatch {
	return CustomerMatch{UUID: c.Uuid, NameMasked: maskName(c.Name), PhoneMasked: maskPhone(c.Phone), KYCTier: c.KycTier}
}
