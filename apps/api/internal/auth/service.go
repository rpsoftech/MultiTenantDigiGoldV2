package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/otpdelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
)

// Errors returned by the service. Handlers map them to HTTP statuses.
var (
	ErrInvalidCredentials = errors.New("auth: invalid credentials")
	ErrInvalidOTP         = errors.New("auth: invalid or expired code")
	ErrInvalidPhone       = errors.New("auth: invalid phone number")
	ErrUnauthorized       = errors.New("auth: unauthorized")
	ErrForbidden          = errors.New("auth: forbidden")
	ErrNotFound           = errors.New("auth: not found")
	ErrSendFailed         = errors.New("auth: could not send code")
	// ErrInvalidCode is a wrong two factor code or recovery code.
	ErrInvalidCode = errors.New("auth: invalid code")
	// ErrMFAUnavailable means a second factor is required but cannot be checked (no master keys configured). Login
	// fails closed instead of skipping the check.
	ErrMFAUnavailable = errors.New("auth: two factor is not available")
	// ErrAlreadyEnrolled is returned when two factor is already set up.
	ErrAlreadyEnrolled = errors.New("auth: two factor already set up")
	// ErrNotEnrolled is returned when a code is needed but two factor was never set up.
	ErrNotEnrolled = errors.New("auth: two factor not set up")
)

// RateLimitedError says a limit was hit and how long to wait.
type RateLimitedError struct{ RetryAfter time.Duration }

func (e *RateLimitedError) Error() string { return "auth: rate limited" }

// Roles of tenant staff. They match the staff_role_t database enum.
const (
	RoleOwner        = "owner"
	RoleCounterStaff = "counter_staff"
	RoleAccountant   = "accountant"
)

// Subject types of a session.
const (
	SubjectStaff    = "staff"
	SubjectCustomer = "customer"
)

// Config tunes lifetimes and limits. Zero values take the defaults from DefaultConfig.
type Config struct {
	// Secret keys the OTP hash. Required.
	Secret []byte

	AccessTTL          time.Duration
	StaffRefreshTTL    time.Duration
	CustomerRefreshTTL time.Duration
	OTPTTL             time.Duration
	OTPMaxAttempts     int16
	// RefreshGrace is how long after a rotation the previous refresh token is only refused. Two requests that
	// race with the same token are not theft; a replay after the grace is, and revokes the session.
	RefreshGrace time.Duration

	RateWindow         time.Duration // window all limits below count in
	OTPResendCooldown  time.Duration
	OTPRequestPerPhone int
	OTPRequestPerIP    int
	OTPVerifyPerPhone  int // failed verifications
	OTPVerifyPerIP     int
	StaffFailPerEmail  int // failed staff logins
	StaffFailPerIP     int
	// CustomerSearchPerStaff is how many customer lookups one staff member may make in the window.
	CustomerSearchPerStaff int
	// CustomerAddPerShop is how many codes one shop may send in the window to add customers at the counter.
	CustomerAddPerShop int

	// Keys seals TOTP secrets at rest (the same master keys as the provider credentials). Without it no one can
	// enrol, and a role in TOTPRequiredRoles cannot sign in at all: it fails closed.
	Keys *secretbox.Keyring
	// TOTPRequiredRoles are the staff roles that must use a second factor. Staff of other roles use one when they
	// have set it up.
	TOTPRequiredRoles []string
	// TOTPIssuer is the name the authenticator app shows. Defaults to "DigiGold".
	TOTPIssuer       string
	MFAChallengeTTL  time.Duration // how long a password step stays valid for the code step
	MFAMaxAttempts   int16         // wrong codes one challenge allows
	TOTPFailPerStaff int           // failed codes per staff member in the window
	TOTPFailPerIP    int

	PlatformSessionTTL time.Duration // lifetime of a platform session, which cannot be refreshed
	ReverifyTTL        time.Duration // how long a code entered again counts for impersonation and account creation
	ImpersonationTTL   time.Duration // lifetime of one impersonation
}

// DefaultConfig returns the production defaults.
func DefaultConfig() Config {
	return Config{
		AccessTTL:              15 * time.Minute,
		StaffRefreshTTL:        7 * 24 * time.Hour,
		CustomerRefreshTTL:     30 * 24 * time.Hour,
		OTPTTL:                 5 * time.Minute,
		OTPMaxAttempts:         5,
		RefreshGrace:           10 * time.Second,
		RateWindow:             15 * time.Minute,
		OTPResendCooldown:      30 * time.Second,
		OTPRequestPerPhone:     5,
		OTPRequestPerIP:        20,
		OTPVerifyPerPhone:      10,
		OTPVerifyPerIP:         30,
		StaffFailPerEmail:      5,
		StaffFailPerIP:         20,
		CustomerSearchPerStaff: 30,
		CustomerAddPerShop:     100,
		TOTPIssuer:             "DigiGold",
		MFAChallengeTTL:        5 * time.Minute,
		MFAMaxAttempts:         5,
		TOTPFailPerStaff:       5,
		TOTPFailPerIP:          20,
		PlatformSessionTTL:     time.Hour,
		ReverifyTTL:            5 * time.Minute,
		ImpersonationTTL:       15 * time.Minute,
	}
}

func (c Config) withDefaults() Config {
	d := DefaultConfig()
	pick := func(v, def time.Duration) time.Duration {
		if v > 0 {
			return v
		}
		return def
	}
	pickN := func(v, def int) int {
		if v > 0 {
			return v
		}
		return def
	}
	c.AccessTTL = pick(c.AccessTTL, d.AccessTTL)
	c.StaffRefreshTTL = pick(c.StaffRefreshTTL, d.StaffRefreshTTL)
	c.CustomerRefreshTTL = pick(c.CustomerRefreshTTL, d.CustomerRefreshTTL)
	c.OTPTTL = pick(c.OTPTTL, d.OTPTTL)
	c.RateWindow = pick(c.RateWindow, d.RateWindow)
	c.RefreshGrace = pick(c.RefreshGrace, d.RefreshGrace)
	c.OTPResendCooldown = pick(c.OTPResendCooldown, d.OTPResendCooldown)
	if c.OTPMaxAttempts <= 0 {
		c.OTPMaxAttempts = d.OTPMaxAttempts
	}
	c.OTPRequestPerPhone = pickN(c.OTPRequestPerPhone, d.OTPRequestPerPhone)
	c.OTPRequestPerIP = pickN(c.OTPRequestPerIP, d.OTPRequestPerIP)
	c.OTPVerifyPerPhone = pickN(c.OTPVerifyPerPhone, d.OTPVerifyPerPhone)
	c.OTPVerifyPerIP = pickN(c.OTPVerifyPerIP, d.OTPVerifyPerIP)
	c.StaffFailPerEmail = pickN(c.StaffFailPerEmail, d.StaffFailPerEmail)
	c.StaffFailPerIP = pickN(c.StaffFailPerIP, d.StaffFailPerIP)
	c.CustomerSearchPerStaff = pickN(c.CustomerSearchPerStaff, d.CustomerSearchPerStaff)
	c.CustomerAddPerShop = pickN(c.CustomerAddPerShop, d.CustomerAddPerShop)
	c.PlatformSessionTTL = pick(c.PlatformSessionTTL, d.PlatformSessionTTL)
	c.ReverifyTTL = pick(c.ReverifyTTL, d.ReverifyTTL)
	c.ImpersonationTTL = pick(c.ImpersonationTTL, d.ImpersonationTTL)
	c.MFAChallengeTTL = pick(c.MFAChallengeTTL, d.MFAChallengeTTL)
	if c.MFAMaxAttempts <= 0 {
		c.MFAMaxAttempts = d.MFAMaxAttempts
	}
	c.TOTPFailPerStaff = pickN(c.TOTPFailPerStaff, d.TOTPFailPerStaff)
	c.TOTPFailPerIP = pickN(c.TOTPFailPerIP, d.TOTPFailPerIP)
	if c.TOTPIssuer == "" {
		c.TOTPIssuer = d.TOTPIssuer
	}
	return c
}

// Service is the authentication core. Every method takes a context that carries the tenant (db.WithTenantID).
type Service struct {
	db  *db.Pool
	otp *otpdelivery.Dispatcher
	cfg Config
	log *slog.Logger
	// Now is the clock. Tests replace it.
	Now func() time.Time
}

// NewService builds the service.
func NewService(pool *db.Pool, otp *otpdelivery.Dispatcher, cfg Config, log *slog.Logger) (*Service, error) {
	if pool == nil || otp == nil || log == nil {
		return nil, errors.New("auth: pool, otp dispatcher and logger are required")
	}
	if len(cfg.Secret) < 32 {
		return nil, errors.New("auth: secret must be at least 32 bytes")
	}
	return &Service{db: pool, otp: otp, cfg: cfg.withDefaults(), log: log, Now: time.Now}, nil
}

// Meta describes the calling client, for sessions and audit rows.
type Meta struct {
	IP        string
	UserAgent string
}

// Subject is who a session belongs to. UUIDs only.
type Subject struct {
	Type string  `json:"type"`
	UUID string  `json:"uuid"`
	Role *string `json:"role,omitempty"` // staff only
}

// Tokens is what login and refresh return.
type Tokens struct {
	TokenType        string    `json:"token_type"`
	AccessToken      string    `json:"access_token"`
	AccessExpiresAt  time.Time `json:"access_expires_at"`
	RefreshToken     string    `json:"refresh_token"`
	RefreshExpiresAt time.Time `json:"refresh_expires_at"`
	Subject          Subject   `json:"subject"`
	// IsNewCustomer is true when this login created the account.
	IsNewCustomer bool `json:"is_new_customer,omitempty"`
	// MFA is set instead of tokens when a staff password was right but a second step is still needed.
	MFA *MFAChallenge `json:"mfa,omitempty"`
	// RecoveryCodes are shown once, when two factor is confirmed. They are never readable again.
	RecoveryCodes []string `json:"recovery_codes,omitempty"`
}

// Principal is the authenticated caller of a request.
type Principal struct {
	SessionUUID string
	Type        string
	SubjectUUID string
	Role        string // staff only
	// Internal ids stay on the server.
	StaffID    int64
	CustomerID int64
	// Impersonation is set when a platform user acts as the shop owner.
	Impersonation *Impersonation
}

// ---------------------------------------------------------------- staff login

// StaffLogin checks email and password and opens a session.
func (s *Service) StaffLogin(ctx context.Context, email, password string, m Meta) (Tokens, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Tokens{}, db.ErrNoTenant
	}
	var (
		out    Tokens
		result error
	)
	err := s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.Now()
		if wait, limited, err := s.limited(ctx, tx, tenantID, now, "staff_fail_email", email, s.cfg.StaffFailPerEmail); err != nil {
			return err
		} else if limited {
			result = &RateLimitedError{RetryAfter: wait}
		} else if wait, limited, err := s.limited(ctx, tx, tenantID, now, "staff_fail_ip", m.IP, s.cfg.StaffFailPerIP); err != nil {
			return err
		} else if limited {
			result = &RateLimitedError{RetryAfter: wait}
		}
		if result != nil {
			return s.audit(ctx, tx, now, tenantID, SubjectStaff, nil, "staff_login_blocked", nil, m.IP, map[string]any{"reason": "rate_limited"})
		}

		staff, err := authdb.New(tx).GetStaffForLogin(ctx, authdb.GetStaffForLoginParams{TenantID: tenantID, Email: email})
		found := err == nil
		staffID, uuid, hash, role, active := staff.ID, staff.Uuid, staff.PasswordHash, staff.Role, staff.Active
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("auth: load staff: %w", err)
		}
		// Always spend one password check, also for unknown and inactive accounts, so timing tells nothing.
		valid := false
		if found {
			valid = VerifyPassword(password, hash)
		} else {
			burnPassword(password)
		}
		if !valid || !active {
			result = ErrInvalidCredentials
			if err := s.addEvent(ctx, tx, tenantID, now, "staff_fail_email", email); err != nil {
				return err
			}
			if err := s.addEvent(ctx, tx, tenantID, now, "staff_fail_ip", m.IP); err != nil {
				return err
			}
			var actor *int64
			if found {
				actor = &staffID
			}
			return s.audit(ctx, tx, now, tenantID, SubjectStaff, actor, "staff_login_failed", nil, m.IP, map[string]any{"email": email})
		}

		// A second step comes first when the role needs it or the member set it up.
		step, err := s.secondStep(ctx, tx, now, tenantID, staffID, role, m)
		if err != nil {
			if errors.Is(err, ErrMFAUnavailable) {
				result = err
				return s.audit(ctx, tx, now, tenantID, SubjectStaff, &staffID, "staff_login_blocked", nil, m.IP, map[string]any{"reason": "two_factor_unavailable"})
			}
			return err
		}
		if step != nil {
			out = Tokens{MFA: step, Subject: Subject{Type: SubjectStaff, UUID: uuid, Role: &role}}
			return s.audit(ctx, tx, now, tenantID, SubjectStaff, &staffID, "staff_login_password_ok", nil, m.IP, map[string]any{"role": role, "next": step.Status})
		}

		out, err = s.openSession(ctx, tx, now, tenantID, Subject{Type: SubjectStaff, UUID: uuid, Role: &role}, staffID, 0, s.cfg.StaffRefreshTTL, m)
		if err != nil {
			return err
		}
		return s.audit(ctx, tx, now, tenantID, SubjectStaff, &staffID, "staff_login", nil, m.IP, map[string]any{"role": role})
	})
	if err != nil {
		return Tokens{}, err
	}
	if result != nil {
		return Tokens{}, result
	}
	return out, nil
}

// ---------------------------------------------------------------- customer otp

// OTPIssued describes a freshly sent code. The code itself is never returned.
type OTPIssued struct {
	ExpiresIn   time.Duration
	ResendAfter time.Duration
}

// RequestOTP creates a code for the phone and queues its delivery: the code waits in Redis under a challenge id and
// the event that delivers it commits with the challenge. Nothing is sent inside the request. It answers the same way
// whether or not the customer exists.
func (s *Service) RequestOTP(ctx context.Context, phoneIn string, m Meta) (OTPIssued, error) {
	phone, ok := NormalizePhone(phoneIn)
	if !ok {
		return OTPIssued{}, ErrInvalidPhone
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return OTPIssued{}, db.ErrNoTenant
	}
	otp, err := newOTP()
	if err != nil {
		return OTPIssued{}, err
	}
	// The code is held before the transaction, so the event can never outrun it.
	challengeID := otpdelivery.NewID()
	if err := s.otp.Hold(ctx, otpdelivery.Challenge{ID: challengeID, Phone: phone, Code: otp, Purpose: notify.PurposeLogin}, s.cfg.OTPTTL); err != nil {
		s.log.ErrorContext(ctx, "otp hold failed", "error", err)
		return OTPIssued{}, ErrSendFailed
	}
	var (
		result error
		ref    events.Ref
	)
	err = s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.Now()
		checks := []struct {
			bucket, key string
			max         int
		}{
			{"otp_request_phone", phone, s.cfg.OTPRequestPerPhone},
			{"otp_request_ip", m.IP, s.cfg.OTPRequestPerIP},
		}
		for _, c := range checks {
			wait, limited, err := s.limited(ctx, tx, tenantID, now, c.bucket, c.key, c.max)
			if err != nil {
				return err
			}
			if limited {
				result = &RateLimitedError{RetryAfter: wait}
				return s.audit(ctx, tx, now, tenantID, SubjectCustomer, nil, "customer_otp_blocked", nil, m.IP,
					map[string]any{"reason": "rate_limited", "phone": maskPhone(phone)})
			}
		}
		// Resend cooldown: the newest code for this phone must be old enough.
		last, err := authdb.New(tx).GetLatestOTPChallengeTime(ctx, authdb.GetLatestOTPChallengeTimeParams{TenantID: tenantID, Phone: phone})
		if err == nil {
			if wait := last.Add(s.cfg.OTPResendCooldown).Sub(now); wait > 0 {
				result = &RateLimitedError{RetryAfter: wait}
				return nil
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("auth: last challenge: %w", err)
		}
		// Only the newest code is valid.
		if err := authdb.New(tx).RetireOTPChallenges(ctx, authdb.RetireOTPChallengesParams{TenantID: tenantID, Phone: phone, Now: now}); err != nil {
			return fmt.Errorf("auth: retire challenges: %w", err)
		}
		_, err2 := authdb.New(tx).CreateOTPChallenge(ctx, authdb.CreateOTPChallengeParams{
			Uuid: challengeID, TenantID: tenantID, Phone: phone, OtpHash: otpHash(s.cfg.Secret, tenantID, phone, otp),
			ExpiresAt: now.Add(s.cfg.OTPTTL), Ip: m.IP, CreatedAt: now})
		if err2 != nil {
			return fmt.Errorf("auth: create challenge: %w", err2)
		}
		if ref, err = s.otp.Enqueue(ctx, tx, tenantID, notify.PurposeLogin, challengeID); err != nil {
			return err
		}
		if err := s.addEvent(ctx, tx, tenantID, now, "otp_request_phone", phone); err != nil {
			return err
		}
		if err := s.addEvent(ctx, tx, tenantID, now, "otp_request_ip", m.IP); err != nil {
			return err
		}
		return s.audit(ctx, tx, now, tenantID, SubjectCustomer, nil, "customer_otp_requested", nil, m.IP,
			map[string]any{"phone": maskPhone(phone)})
	})
	if err != nil || result != nil {
		s.otp.Drop(ctx, challengeID) // nothing will deliver it
		if err != nil {
			return OTPIssued{}, err
		}
		return OTPIssued{}, result
	}
	s.otp.Publish(ctx, ref)
	return OTPIssued{ExpiresIn: s.cfg.OTPTTL, ResendAfter: s.cfg.OTPResendCooldown}, nil
}

// VerifyOTP checks the code and opens a customer session. The customer account is created on first login.
func (s *Service) VerifyOTP(ctx context.Context, phoneIn, otp string, m Meta) (Tokens, error) {
	phone, ok := NormalizePhone(phoneIn)
	if !ok {
		return Tokens{}, ErrInvalidPhone
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Tokens{}, db.ErrNoTenant
	}
	var (
		out    Tokens
		result error
	)
	err := s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.Now()
		for _, c := range []struct {
			bucket, key string
			max         int
		}{
			{"otp_verify_phone", phone, s.cfg.OTPVerifyPerPhone},
			{"otp_verify_ip", m.IP, s.cfg.OTPVerifyPerIP},
		} {
			wait, limited, err := s.limited(ctx, tx, tenantID, now, c.bucket, c.key, c.max)
			if err != nil {
				return err
			}
			if limited {
				result = &RateLimitedError{RetryAfter: wait}
				return s.audit(ctx, tx, now, tenantID, SubjectCustomer, nil, "customer_login_blocked", nil, m.IP,
					map[string]any{"reason": "rate_limited", "phone": maskPhone(phone)})
			}
		}

		fail := func() error {
			result = ErrInvalidOTP
			if err := s.addEvent(ctx, tx, tenantID, now, "otp_verify_phone", phone); err != nil {
				return err
			}
			if err := s.addEvent(ctx, tx, tenantID, now, "otp_verify_ip", m.IP); err != nil {
				return err
			}
			return s.audit(ctx, tx, now, tenantID, SubjectCustomer, nil, "customer_login_failed", nil, m.IP,
				map[string]any{"phone": maskPhone(phone)})
		}

		q := authdb.New(tx)
		ch, err := q.GetActiveOTPChallengeForUpdate(ctx, authdb.GetActiveOTPChallengeForUpdateParams{TenantID: tenantID, Phone: phone, Now: now})
		id, hash, attempts := ch.ID, ch.OtpHash, ch.Attempts
		if errors.Is(err, pgx.ErrNoRows) {
			return fail()
		}
		if err != nil {
			return fmt.Errorf("auth: load challenge: %w", err)
		}
		if !equalHash(hash, otpHash(s.cfg.Secret, tenantID, phone, strings.TrimSpace(otp))) {
			attempts++
			var consumed *time.Time
			if attempts >= s.cfg.OTPMaxAttempts {
				consumed = &now // out of tries: the code is dead
			}
			if err := q.CountOTPAttempt(ctx, authdb.CountOTPAttemptParams{ID: id, Attempts: attempts, ConsumedAt: consumed}); err != nil {
				return fmt.Errorf("auth: count attempt: %w", err)
			}
			return fail()
		}
		if err := q.ConsumeOTPChallenge(ctx, authdb.ConsumeOTPChallengeParams{ID: id, ConsumedAt: now}); err != nil {
			return fmt.Errorf("auth: consume challenge: %w", err)
		}

		// The no-op update makes RETURNING work on conflict. xmax is 0 only for a freshly inserted row.
		cust, err := q.UpsertCustomerByPhone(ctx, authdb.UpsertCustomerByPhoneParams{TenantID: tenantID, Phone: phone})
		if err != nil {
			return fmt.Errorf("auth: upsert customer: %w", err)
		}
		// A lapsed shop is read only: its customers sign in, nobody new registers. The rollback drops the row.
		if t, ok := tenancy.FromContext(ctx); ok && t.Status == tenancy.StatusLapsed && cust.Created {
			return tenancy.ErrLapsed
		}
		customerID, uuid, created := cust.ID, cust.Uuid, cust.Created
		out, err = s.openSession(ctx, tx, now, tenantID, Subject{Type: SubjectCustomer, UUID: uuid}, 0, customerID, s.cfg.CustomerRefreshTTL, m)
		if err != nil {
			return err
		}
		out.IsNewCustomer = created
		return s.audit(ctx, tx, now, tenantID, SubjectCustomer, &customerID, "customer_login", nil, m.IP, map[string]any{"new_customer": created})
	})
	if err != nil {
		return Tokens{}, err
	}
	if result != nil {
		return Tokens{}, result
	}
	return out, nil
}

// ---------------------------------------------------------------- sessions

// openSession inserts a session and returns its tokens.
func (s *Service) openSession(ctx context.Context, tx pgx.Tx, now time.Time, tenantID int64, sub Subject,
	staffID, customerID int64, refreshTTL time.Duration, m Meta) (Tokens, error) {
	access, accessHash, err := newToken(accessPrefix)
	if err != nil {
		return Tokens{}, err
	}
	refresh, refreshHash, err := newToken(refreshPrefix)
	if err != nil {
		return Tokens{}, err
	}
	t := Tokens{
		TokenType: "Bearer", AccessToken: access, AccessExpiresAt: now.Add(s.cfg.AccessTTL),
		RefreshToken: refresh, RefreshExpiresAt: now.Add(refreshTTL), Subject: sub,
	}
	ua := truncate(m.UserAgent, 300)
	if err := authdb.New(tx).CreateSession(ctx, authdb.CreateSessionParams{
		TenantID: tenantID, SubjectType: sub.Type, StaffID: staffID, CustomerID: customerID,
		AccessHash: accessHash, AccessExpiresAt: t.AccessExpiresAt, RefreshHash: refreshHash,
		RefreshExpiresAt: t.RefreshExpiresAt, Ip: m.IP, UserAgent: &ua, Now: now}); err != nil {
		return Tokens{}, fmt.Errorf("auth: create session: %w", err)
	}
	return t, nil
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// Refresh swaps a refresh token for a new pair. The old refresh token stops working. Presenting a token that was
// already rotated means it leaked, so the whole session is revoked.
func (s *Service) Refresh(ctx context.Context, refreshToken string, m Meta) (Tokens, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Tokens{}, db.ErrNoTenant
	}
	if !strings.HasPrefix(refreshToken, refreshPrefix) {
		return Tokens{}, ErrUnauthorized
	}
	h := hashToken(refreshToken)
	var (
		out    Tokens
		result error
	)
	err := s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.Now()
		sess, err := authdb.New(tx).GetSessionByRefreshHashForUpdate(ctx,
			authdb.GetSessionByRefreshHashForUpdateParams{TenantID: tenantID, RefreshHash: h})
		id, sessUUID, typ, staffID, customerID := sess.ID, sess.Uuid, sess.SubjectType, sess.StaffID, sess.CustomerID
		refreshExp, revoked, current, lastUsed := sess.RefreshExpiresAt, sess.RevokedAt, sess.RefreshHash, sess.LastUsedAt
		if errors.Is(err, pgx.ErrNoRows) {
			result = ErrUnauthorized
			return nil
		}
		if err != nil {
			return fmt.Errorf("auth: load session: %w", err)
		}
		if revoked != nil || !refreshExp.After(now) {
			result = ErrUnauthorized
			return nil
		}
		if !equalHash(current, h) {
			if now.Sub(lastUsed) <= s.cfg.RefreshGrace {
				// Two requests raced with the same token and the other one won. Refuse this one, leave the
				// session alone: the winner holds the live tokens.
				result = ErrUnauthorized
				return nil
			}
			// An old token came back after the grace: treat the session as stolen.
			result = ErrUnauthorized
			if err := s.revokeByID(ctx, tx, now, id, "refresh_reuse"); err != nil {
				return err
			}
			return s.audit(ctx, tx, now, tenantID, typ, firstNonNil(staffID, customerID), "session_revoked", &id, m.IP,
				map[string]any{"reason": "refresh_reuse", "session": sessUUID})
		}

		sub, err := s.loadSubject(ctx, tx, tenantID, typ, staffID, customerID)
		if errors.Is(err, ErrUnauthorized) {
			result = ErrUnauthorized
			return s.revokeByID(ctx, tx, now, id, "subject_inactive")
		}
		if err != nil {
			return err
		}

		access, accessHash, err := newToken(accessPrefix)
		if err != nil {
			return err
		}
		refresh, refreshHash, err := newToken(refreshPrefix)
		if err != nil {
			return err
		}
		ttl := s.cfg.CustomerRefreshTTL
		if typ == SubjectStaff {
			ttl = s.cfg.StaffRefreshTTL
		}
		out = Tokens{TokenType: "Bearer", AccessToken: access, AccessExpiresAt: now.Add(s.cfg.AccessTTL),
			RefreshToken: refresh, RefreshExpiresAt: now.Add(ttl), Subject: sub}
		if err := authdb.New(tx).RotateSession(ctx, authdb.RotateSessionParams{
			ID: id, AccessHash: accessHash, AccessExpiresAt: out.AccessExpiresAt, RefreshHash: refreshHash,
			PrevRefreshHash: &h, RefreshExpiresAt: out.RefreshExpiresAt, LastUsedAt: now}); err != nil {
			return fmt.Errorf("auth: rotate session: %w", err)
		}
		return nil
	})
	if err != nil {
		return Tokens{}, err
	}
	if result != nil {
		return Tokens{}, result
	}
	return out, nil
}

func firstNonNil(a, b *int64) *int64 {
	if a != nil {
		return a
	}
	return b
}

// loadSubject reads the subject of a session and fails with ErrUnauthorized when it is gone or inactive.
func (s *Service) loadSubject(ctx context.Context, tx pgx.Tx, tenantID int64, typ string, staffID, customerID *int64) (Subject, error) {
	if typ == SubjectStaff && staffID != nil {
		st, err := authdb.New(tx).GetStaffSubject(ctx, authdb.GetStaffSubjectParams{TenantID: tenantID, ID: *staffID})
		uuid, role, active := st.Uuid, st.Role, st.Active
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !active) {
			return Subject{}, ErrUnauthorized
		}
		if err != nil {
			return Subject{}, fmt.Errorf("auth: load staff: %w", err)
		}
		return Subject{Type: SubjectStaff, UUID: uuid, Role: &role}, nil
	}
	if typ == SubjectCustomer && customerID != nil {
		uuid, err := authdb.New(tx).GetCustomerSubject(ctx, authdb.GetCustomerSubjectParams{TenantID: tenantID, ID: *customerID})
		if errors.Is(err, pgx.ErrNoRows) {
			return Subject{}, ErrUnauthorized
		}
		if err != nil {
			return Subject{}, fmt.Errorf("auth: load customer: %w", err)
		}
		return Subject{Type: SubjectCustomer, UUID: uuid}, nil
	}
	return Subject{}, ErrUnauthorized
}

// Authenticate resolves an access token to its principal. Revoked, expired and cross-tenant tokens fail.
func (s *Service) Authenticate(ctx context.Context, accessToken string) (Principal, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Principal{}, db.ErrNoTenant
	}
	if strings.HasPrefix(accessToken, impersonationPrefix) {
		return s.authenticateImpersonation(ctx, tenantID, accessToken)
	}
	if !strings.HasPrefix(accessToken, accessPrefix) {
		return Principal{}, ErrUnauthorized
	}
	var (
		p          Principal
		staffID    *int64
		customerID *int64
		sub        Subject
	)
	err := s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		sess, err := authdb.New(tx).GetSessionByAccessHash(ctx,
			authdb.GetSessionByAccessHashParams{TenantID: tenantID, AccessHash: hashToken(accessToken)})
		p.SessionUUID, p.Type, staffID, customerID = sess.Uuid, sess.SubjectType, sess.StaffID, sess.CustomerID
		exp, revoked := sess.AccessExpiresAt, sess.RevokedAt
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnauthorized
		}
		if err != nil {
			return fmt.Errorf("auth: load session: %w", err)
		}
		if revoked != nil || !exp.After(s.Now()) {
			return ErrUnauthorized
		}
		// Re-check the subject on every request, so deactivating a staff member takes effect at once.
		sub, err = s.loadSubject(ctx, tx, tenantID, p.Type, staffID, customerID)
		return err
	})
	if err != nil {
		return Principal{}, err
	}
	p.SubjectUUID = sub.UUID
	if sub.Role != nil {
		p.Role = *sub.Role
	}
	if staffID != nil {
		p.StaffID = *staffID
	}
	if customerID != nil {
		p.CustomerID = *customerID
	}
	return p, nil
}

// Logout revokes the caller's own session. An impersonation is ended instead.
func (s *Service) Logout(ctx context.Context, p Principal, m Meta) error {
	if p.Impersonation != nil {
		return s.endOwnImpersonation(ctx, p, m)
	}
	return s.revoke(ctx, p, m, "logout", func(q *authdb.Queries, tenantID int64, now time.Time) (int64, error) {
		return q.RevokeSessionByUUID(ctx, authdb.RevokeSessionByUUIDParams{TenantID: tenantID, SessionUuid: p.SessionUUID, Now: now, Reason: "logout"})
	})
}

// LogoutAll revokes every session of the caller, on every device.
func (s *Service) LogoutAll(ctx context.Context, p Principal, m Meta) error {
	if p.Impersonation != nil {
		return s.endOwnImpersonation(ctx, p, m)
	}
	return s.revoke(ctx, p, m, "logout_all", func(q *authdb.Queries, tenantID int64, now time.Time) (int64, error) {
		if p.Type == SubjectStaff {
			return q.RevokeStaffSessions(ctx, authdb.RevokeStaffSessionsParams{TenantID: tenantID, StaffID: p.StaffID, Now: now, Reason: "logout_all"})
		}
		return q.RevokeCustomerSessions(ctx, authdb.RevokeCustomerSessionsParams{TenantID: tenantID, CustomerID: p.CustomerID, Now: now, Reason: "logout_all"})
	})
}

func (s *Service) revoke(ctx context.Context, p Principal, m Meta, reason string,
	run func(q *authdb.Queries, tenantID int64, now time.Time) (int64, error)) error {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	return s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.Now()
		n, err := run(authdb.New(tx), tenantID, now)
		if err != nil {
			return fmt.Errorf("auth: revoke: %w", err)
		}
		return s.audit(ctx, tx, now, tenantID, p.Type, p.actorID(), reason, nil, m.IP, map[string]any{"sessions": n})
	})
}

func (s *Service) endOwnImpersonation(ctx context.Context, p Principal, m Meta) error {
	return s.platformTx(ctx, func(ctx context.Context, tx pgx.Tx, q *authdb.Queries) error {
		return s.endImpersonations(ctx, q, s.Now(), endFilter{sessionUUID: p.Impersonation.UUID, reason: "ended", ip: m.IP})
	})
}

func (p Principal) actorID() *int64 {
	if p.Type == SubjectStaff {
		return &p.StaffID
	}
	return &p.CustomerID
}

// RevokeSession lets an owner end any session of the tenant, for a lost phone or a staff member who left.
func (s *Service) RevokeSession(ctx context.Context, p Principal, sessionUUID string, m Meta) error {
	if p.Type != SubjectStaff || p.Role != RoleOwner {
		return ErrForbidden
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	return s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.Now()
		id, err := authdb.New(tx).OwnerRevokeSession(ctx, authdb.OwnerRevokeSessionParams{TenantID: tenantID, SessionUuid: sessionUUID, Now: now})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("auth: revoke session: %w", err)
		}
		return s.audit(ctx, tx, now, tenantID, SubjectStaff, &p.StaffID, "session_revoked", &id, m.IP,
			map[string]any{"reason": "owner_revoked", "session": sessionUUID})
	})
}

func (s *Service) revokeByID(ctx context.Context, tx pgx.Tx, now time.Time, id int64, reason string) error {
	if err := authdb.New(tx).RevokeSessionByID(ctx, authdb.RevokeSessionByIDParams{ID: id, Now: now, Reason: reason}); err != nil {
		return fmt.Errorf("auth: revoke: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------- rate limit and audit

// limited reports whether bucket/key already used max events in the window, and how long until a slot frees.
// An advisory lock serialises concurrent checks of the same key until the transaction ends.
func (s *Service) limited(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time, bucket, key string, max int) (time.Duration, bool, error) {
	if key == "" {
		return 0, false, nil
	}
	q := authdb.New(tx)
	if err := q.AcquireRateLock(ctx, fmt.Sprintf("%d|%s|%s", tenantID, bucket, key)); err != nil {
		return 0, false, fmt.Errorf("auth: lock: %w", err)
	}
	ev, err := q.CountRateEvents(ctx, authdb.CountRateEventsParams{
		TenantID: tenantID, Bucket: bucket, Key: key, Since: now.Add(-s.cfg.RateWindow)})
	if err != nil {
		return 0, false, fmt.Errorf("auth: count events: %w", err)
	}
	if ev.N == 0 || ev.N < int64(max) {
		return 0, false, nil
	}
	return ev.Oldest.Add(s.cfg.RateWindow).Sub(now), true, nil
}

func (s *Service) addEvent(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time, bucket, key string) error {
	if key == "" {
		return nil
	}
	q := authdb.New(tx)
	if err := q.AddRateEvent(ctx, authdb.AddRateEventParams{TenantID: tenantID, Bucket: bucket, Key: key, CreatedAt: now}); err != nil {
		return fmt.Errorf("auth: record event: %w", err)
	}
	// Keep the table small: events outside the window can never matter again.
	if err := q.TrimRateEvents(ctx, authdb.TrimRateEventsParams{
		TenantID: tenantID, Bucket: bucket, Key: key, Before: now.Add(-s.cfg.RateWindow)}); err != nil {
		return fmt.Errorf("auth: trim events: %w", err)
	}
	return nil
}

// audit appends one audit_logs row. Never put secrets in detail.
func (s *Service) audit(ctx context.Context, tx pgx.Tx, now time.Time, tenantID int64, actorType string, actorID *int64,
	action string, entityID *int64, ip string, detail map[string]any) error {
	raw, err := json.Marshal(detail)
	if err != nil {
		return fmt.Errorf("auth: audit detail: %w", err)
	}
	var entity *string
	if entityID != nil {
		e := "auth_session"
		entity = &e
	}
	if err := authdb.New(tx).InsertAuditLog(ctx, authdb.InsertAuditLogParams{
		TenantID: tenantID, ActorType: actorType, ActorID: actorID, Action: action, Entity: entity,
		EntityID: entityID, Ip: ip, Detail: raw, CreatedAt: now}); err != nil {
		return fmt.Errorf("auth: audit: %w", err)
	}
	return nil
}
