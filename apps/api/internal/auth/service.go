package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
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

	RateWindow         time.Duration // window all limits below count in
	OTPResendCooldown  time.Duration
	OTPRequestPerPhone int
	OTPRequestPerIP    int
	OTPVerifyPerPhone  int // failed verifications
	OTPVerifyPerIP     int
	StaffFailPerEmail  int // failed staff logins
	StaffFailPerIP     int
}

// DefaultConfig returns the production defaults.
func DefaultConfig() Config {
	return Config{
		AccessTTL:          15 * time.Minute,
		StaffRefreshTTL:    7 * 24 * time.Hour,
		CustomerRefreshTTL: 30 * 24 * time.Hour,
		OTPTTL:             5 * time.Minute,
		OTPMaxAttempts:     5,
		RateWindow:         15 * time.Minute,
		OTPResendCooldown:  30 * time.Second,
		OTPRequestPerPhone: 5,
		OTPRequestPerIP:    20,
		OTPVerifyPerPhone:  10,
		OTPVerifyPerIP:     30,
		StaffFailPerEmail:  5,
		StaffFailPerIP:     20,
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
	return c
}

// Service is the authentication core. Every method takes a context that carries the tenant (db.WithTenantID).
type Service struct {
	db     *db.Pool
	sender OTPSender
	cfg    Config
	log    *slog.Logger
	// Now is the clock. Tests replace it.
	Now func() time.Time
}

// NewService builds the service.
func NewService(pool *db.Pool, sender OTPSender, cfg Config, log *slog.Logger) (*Service, error) {
	if pool == nil || sender == nil || log == nil {
		return nil, errors.New("auth: pool, sender and logger are required")
	}
	if len(cfg.Secret) < 32 {
		return nil, errors.New("auth: secret must be at least 32 bytes")
	}
	return &Service{db: pool, sender: sender, cfg: cfg.withDefaults(), log: log, Now: time.Now}, nil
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

		var (
			staffID int64
			uuid    string
			hash    string
			role    string
			active  bool
		)
		err := tx.QueryRow(ctx,
			`SELECT id, uuid::text, password_hash, role::text, active FROM staff_users
			  WHERE tenant_id = $1 AND email = $2 AND role IS NOT NULL`, tenantID, email).
			Scan(&staffID, &uuid, &hash, &role, &active)
		found := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("auth: load staff: %w", err)
		}
		if !found {
			burnPassword(password)
		}
		if !found || !active || !VerifyPassword(password, hash) {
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

// RequestOTP creates a code for the phone and sends it. It answers the same way whether or not the customer exists.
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
	var result error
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
		var last time.Time
		err := tx.QueryRow(ctx,
			`SELECT created_at FROM otp_challenges WHERE tenant_id = $1 AND phone = $2 ORDER BY created_at DESC LIMIT 1`,
			tenantID, phone).Scan(&last)
		if err == nil {
			if wait := last.Add(s.cfg.OTPResendCooldown).Sub(now); wait > 0 {
				result = &RateLimitedError{RetryAfter: wait}
				return nil
			}
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("auth: last challenge: %w", err)
		}
		// Only the newest code is valid.
		if _, err := tx.Exec(ctx,
			`UPDATE otp_challenges SET consumed_at = $3 WHERE tenant_id = $1 AND phone = $2 AND consumed_at IS NULL`,
			tenantID, phone, now); err != nil {
			return fmt.Errorf("auth: retire challenges: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO otp_challenges (tenant_id, phone, otp_hash, expires_at, ip, created_at)
			 VALUES ($1, $2, $3, $4, NULLIF($5::text, '')::inet, $6)`,
			tenantID, phone, otpHash(s.cfg.Secret, tenantID, phone, otp), now.Add(s.cfg.OTPTTL), m.IP, now); err != nil {
			return fmt.Errorf("auth: create challenge: %w", err)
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
	if err != nil {
		return OTPIssued{}, err
	}
	if result != nil {
		return OTPIssued{}, result
	}
	if err := s.sender.SendOTP(ctx, phone, otp); err != nil {
		s.log.ErrorContext(ctx, "otp send failed", "error", err)
		return OTPIssued{}, ErrSendFailed
	}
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

		var (
			id       int64
			hash     string
			attempts int16
		)
		err := tx.QueryRow(ctx,
			`SELECT id, otp_hash, attempts FROM otp_challenges
			  WHERE tenant_id = $1 AND phone = $2 AND consumed_at IS NULL AND expires_at > $3
			  ORDER BY created_at DESC LIMIT 1 FOR UPDATE`, tenantID, phone, now).Scan(&id, &hash, &attempts)
		if errors.Is(err, pgx.ErrNoRows) {
			return fail()
		}
		if err != nil {
			return fmt.Errorf("auth: load challenge: %w", err)
		}
		if !equalHash(hash, otpHash(s.cfg.Secret, tenantID, phone, strings.TrimSpace(otp))) {
			attempts++
			consumed := any(nil)
			if attempts >= s.cfg.OTPMaxAttempts {
				consumed = now // out of tries: the code is dead
			}
			if _, err := tx.Exec(ctx, `UPDATE otp_challenges SET attempts = $2, consumed_at = $3 WHERE id = $1`,
				id, attempts, consumed); err != nil {
				return fmt.Errorf("auth: count attempt: %w", err)
			}
			return fail()
		}
		if _, err := tx.Exec(ctx, `UPDATE otp_challenges SET consumed_at = $2 WHERE id = $1`, id, now); err != nil {
			return fmt.Errorf("auth: consume challenge: %w", err)
		}

		// The no-op update makes RETURNING work on conflict. xmax is 0 only for a freshly inserted row.
		var (
			customerID int64
			uuid       string
			created    bool
		)
		if err := tx.QueryRow(ctx,
			`INSERT INTO customers (tenant_id, phone) VALUES ($1, $2)
			 ON CONFLICT (tenant_id, phone) DO UPDATE SET phone = EXCLUDED.phone
			 RETURNING id, uuid::text, (xmax = 0)`, tenantID, phone).Scan(&customerID, &uuid, &created); err != nil {
			return fmt.Errorf("auth: upsert customer: %w", err)
		}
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
	if _, err := tx.Exec(ctx,
		`INSERT INTO auth_sessions (tenant_id, subject_type, staff_id, customer_id, access_hash, access_expires_at,
		        refresh_hash, refresh_expires_at, ip, user_agent, created_at, last_used_at)
		 VALUES ($1, $2, NULLIF($3::bigint, 0), NULLIF($4::bigint, 0), $5, $6, $7, $8, NULLIF($9::text, '')::inet, $10, $11, $11)`,
		tenantID, sub.Type, staffID, customerID, accessHash, t.AccessExpiresAt, refreshHash, t.RefreshExpiresAt,
		m.IP, truncate(m.UserAgent, 300), now); err != nil {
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
		var (
			id         int64
			sessUUID   string
			typ        string
			staffID    *int64
			customerID *int64
			refreshExp time.Time
			revoked    *time.Time
			current    string
		)
		err := tx.QueryRow(ctx,
			`SELECT id, uuid::text, subject_type, staff_id, customer_id, refresh_expires_at, revoked_at, refresh_hash
			   FROM auth_sessions
			  WHERE tenant_id = $1 AND (refresh_hash = $2 OR prev_refresh_hash = $2) FOR UPDATE`, tenantID, h).
			Scan(&id, &sessUUID, &typ, &staffID, &customerID, &refreshExp, &revoked, &current)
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
			// An old token came back: treat the session as stolen.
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
		if _, err := tx.Exec(ctx,
			`UPDATE auth_sessions SET access_hash = $2, access_expires_at = $3, refresh_hash = $4, prev_refresh_hash = $5,
			        refresh_expires_at = $6, last_used_at = $7 WHERE id = $1`,
			id, accessHash, out.AccessExpiresAt, refreshHash, h, out.RefreshExpiresAt, now); err != nil {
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
		var uuid, role string
		var active bool
		err := tx.QueryRow(ctx, `SELECT uuid::text, role::text, active FROM staff_users WHERE tenant_id = $1 AND id = $2 AND role IS NOT NULL`,
			tenantID, *staffID).Scan(&uuid, &role, &active)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !active) {
			return Subject{}, ErrUnauthorized
		}
		if err != nil {
			return Subject{}, fmt.Errorf("auth: load staff: %w", err)
		}
		return Subject{Type: SubjectStaff, UUID: uuid, Role: &role}, nil
	}
	if typ == SubjectCustomer && customerID != nil {
		var uuid string
		err := tx.QueryRow(ctx, `SELECT uuid::text FROM customers WHERE tenant_id = $1 AND id = $2`, tenantID, *customerID).Scan(&uuid)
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
	if !strings.HasPrefix(accessToken, accessPrefix) {
		return Principal{}, ErrUnauthorized
	}
	var (
		p          Principal
		staffID    *int64
		customerID *int64
		exp        time.Time
		revoked    *time.Time
	)
	err := s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx,
			`SELECT uuid::text, subject_type, staff_id, customer_id, access_expires_at, revoked_at
			   FROM auth_sessions WHERE tenant_id = $1 AND access_hash = $2`, tenantID, hashToken(accessToken)).
			Scan(&p.SessionUUID, &p.Type, &staffID, &customerID, &exp, &revoked)
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Principal{}, ErrUnauthorized
	}
	if err != nil {
		return Principal{}, fmt.Errorf("auth: load session: %w", err)
	}
	if revoked != nil || !exp.After(s.Now()) {
		return Principal{}, ErrUnauthorized
	}
	// Re-check the subject on every request, so deactivating a staff member takes effect at once.
	var sub Subject
	err = s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var e error
		sub, e = s.loadSubject(ctx, tx, tenantID, p.Type, staffID, customerID)
		return e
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

// Logout revokes the caller's own session.
func (s *Service) Logout(ctx context.Context, p Principal, m Meta) error {
	return s.revoke(ctx, p, m, "logout", `uuid = $2::uuid`, p.SessionUUID)
}

// LogoutAll revokes every session of the caller, on every device.
func (s *Service) LogoutAll(ctx context.Context, p Principal, m Meta) error {
	if p.Type == SubjectStaff {
		return s.revoke(ctx, p, m, "logout_all", `staff_id = $2::bigint`, p.StaffID)
	}
	return s.revoke(ctx, p, m, "logout_all", `customer_id = $2::bigint`, p.CustomerID)
}

func (s *Service) revoke(ctx context.Context, p Principal, m Meta, reason, where string, arg any) error {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	return s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.Now()
		tag, err := tx.Exec(ctx,
			`UPDATE auth_sessions SET revoked_at = $3, revoke_reason = $4 WHERE tenant_id = $1 AND revoked_at IS NULL AND `+where,
			tenantID, arg, now, reason)
		if err != nil {
			return fmt.Errorf("auth: revoke: %w", err)
		}
		return s.audit(ctx, tx, now, tenantID, p.Type, p.actorID(), reason, nil, m.IP, map[string]any{"sessions": tag.RowsAffected()})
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
		var id int64
		err := tx.QueryRow(ctx,
			`UPDATE auth_sessions SET revoked_at = COALESCE(revoked_at, $3), revoke_reason = COALESCE(revoke_reason, 'owner_revoked')
			  WHERE tenant_id = $1 AND uuid = $2::uuid RETURNING id`, tenantID, sessionUUID, now).Scan(&id)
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
	if _, err := tx.Exec(ctx, `UPDATE auth_sessions SET revoked_at = $2, revoke_reason = $3 WHERE id = $1 AND revoked_at IS NULL`,
		id, now, reason); err != nil {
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
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`,
		fmt.Sprintf("%d|%s|%s", tenantID, bucket, key)); err != nil {
		return 0, false, fmt.Errorf("auth: lock: %w", err)
	}
	var n int
	var oldest *time.Time
	if err := tx.QueryRow(ctx,
		`SELECT count(*), min(created_at) FROM auth_rate_events
		  WHERE tenant_id = $1 AND bucket = $2 AND key = $3 AND created_at > $4`,
		tenantID, bucket, key, now.Add(-s.cfg.RateWindow)).Scan(&n, &oldest); err != nil {
		return 0, false, fmt.Errorf("auth: count events: %w", err)
	}
	if n < max || oldest == nil {
		return 0, false, nil
	}
	return oldest.Add(s.cfg.RateWindow).Sub(now), true, nil
}

func (s *Service) addEvent(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time, bucket, key string) error {
	if key == "" {
		return nil
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO auth_rate_events (tenant_id, bucket, key, created_at) VALUES ($1, $2, $3, $4)`,
		tenantID, bucket, key, now); err != nil {
		return fmt.Errorf("auth: record event: %w", err)
	}
	// Keep the table small: events outside the window can never matter again.
	if _, err := tx.Exec(ctx,
		`DELETE FROM auth_rate_events WHERE tenant_id = $1 AND bucket = $2 AND key = $3 AND created_at <= $4`,
		tenantID, bucket, key, now.Add(-s.cfg.RateWindow)); err != nil {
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
	entity := any(nil)
	if entityID != nil {
		entity = "auth_session"
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO audit_logs (tenant_id, actor_type, actor_id, action, entity, entity_id, ip, detail, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, NULLIF($7::text, '')::inet, $8, $9)`,
		tenantID, actorType, actorID, action, entity, entityID, ip, raw, now); err != nil {
		return fmt.Errorf("auth: audit: %w", err)
	}
	return nil
}
