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
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
)

// Platform (super admin) sign in. Platform users are platform staff only, never shop owners. A second factor is
// mandatory for every one of them: a password alone never yields a session, and without master keys nobody signs in.
//
//	password ok -> MFAChallenge "required"            -> PlatformVerifyMFA               -> session
//	            -> MFAChallenge "enrollment_required" -> PlatformBeginEnrollment, PlatformConfirmEnrollment -> session
//
// A session has no refresh token. Creating accounts and impersonating a tenant need the authenticator code entered
// again shortly before (PlatformReverify).

// Platform roles (staff_users.platform_role).
const (
	PlatformSupport = "support"
	PlatformGod     = "god"
)

const (
	platformPrefix    = "dgp_"
	platformMFAPrefix = "dgpm_"
)

var (
	// ErrReverifyRequired means the action needs the authenticator code entered again.
	ErrReverifyRequired = errors.New("auth: enter your authenticator code again")
	// ErrPlatformTaken means a platform account already has the address, where another platform account was asked for.
	ErrPlatformTaken = errors.New("auth: a platform account already uses this email")
	// ErrShopAccount means the address belongs to a shop's staff, who never get platform accounts.
	ErrShopAccount = errors.New("auth: this email belongs to a shop account")
	// ErrPlatformEmail means the address belongs to a platform account, which never joins a shop's staff.
	ErrPlatformEmail = errors.New("auth: this email belongs to a platform account")
	// ErrPlatformRole means the value is not a platform role.
	ErrPlatformRole = errors.New("auth: unknown platform role")
	// ErrSelf means a platform user tried to deactivate their own account.
	ErrSelf = errors.New("auth: you cannot change your own account")
)

// PlatformAdmin is a signed in platform user.
type PlatformAdmin struct {
	StaffID     int64
	UUID        string
	Email       string
	Role        string
	SessionID   int64
	SessionUUID string
	// ReverifiedAt is when the authenticator code was last entered again, nil if never in this session.
	ReverifiedAt *time.Time
	// PasswordChangeRequired is set after a reset by another user: nothing works before the password is changed.
	PasswordChangeRequired bool
}

// PlatformTokens is what a completed platform sign in returns. There is no refresh token.
type PlatformTokens struct {
	TokenType       string    `json:"token_type"`
	AccessToken     string    `json:"access_token"`
	AccessExpiresAt time.Time `json:"access_expires_at"`
	Role            string    `json:"role"`
	UUID            string    `json:"uuid"`
	// PasswordChangeRequired is true when the account has to choose a new password before anything else.
	PasswordChangeRequired bool `json:"password_change_required"`
	// RecoveryCodes are shown once, when two factor is first confirmed.
	RecoveryCodes []string `json:"recovery_codes,omitempty"`
}

// PlatformAccount is one platform user as the list shows it.
type PlatformAccount struct {
	UUID      string    `json:"uuid"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	Active    bool      `json:"active"`
	TwoFactor bool      `json:"two_factor"`
	CreatedAt time.Time `json:"created_at"`
}

// platformTx runs fn in a transaction that sees the platform tables and no tenant's data.
func (s *Service) platformTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx, q *authdb.Queries) error) error {
	return s.db.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := authdb.New(tx)
		if err := q.EnablePlatform(ctx); err != nil {
			return fmt.Errorf("auth: enable platform: %w", err)
		}
		return fn(ctx, tx, q)
	})
}

type platformEvent struct {
	tenantID     int64 // 0 for an event of the platform itself
	actorType    string
	actorID      int64
	impersonated int64
	action       string
	entity       string
	entityID     int64
	ip           string
	detail       map[string]any
}

// platformAudit appends one audit row in a platform enabled transaction.
func platformAudit(ctx context.Context, q *authdb.Queries, now time.Time, e platformEvent) error {
	raw, err := json.Marshal(e.detail)
	if err != nil {
		return fmt.Errorf("auth: audit detail: %w", err)
	}
	p := authdb.InsertPlatformAuditLogParams{TenantID: e.tenantID, ActorType: e.actorType, Action: e.action,
		Ip: e.ip, Detail: raw, CreatedAt: now}
	if p.ActorType == "" {
		p.ActorType = db.OperatorPlatform
	}
	if e.actorID > 0 {
		p.ActorID = &e.actorID
	}
	if e.impersonated > 0 {
		p.ImpersonatedTenantID = &e.impersonated
	}
	if e.entity != "" {
		p.Entity = &e.entity
	}
	if e.entityID > 0 {
		p.EntityID = &e.entityID
	}
	if err := q.InsertPlatformAuditLog(ctx, p); err != nil {
		return fmt.Errorf("auth: audit: %w", err)
	}
	return nil
}

// platformLimited is limited for the platform's own counters.
func (s *Service) platformLimited(ctx context.Context, q *authdb.Queries, now time.Time, bucket, key string, max int) (time.Duration, bool, error) {
	if key == "" {
		return 0, false, nil
	}
	if err := q.AcquireRateLock(ctx, "platform|"+bucket+"|"+key); err != nil {
		return 0, false, fmt.Errorf("auth: lock: %w", err)
	}
	ev, err := q.CountPlatformRateEvents(ctx, authdb.CountPlatformRateEventsParams{Bucket: bucket, Key: key, Since: now.Add(-s.cfg.RateWindow)})
	if err != nil {
		return 0, false, fmt.Errorf("auth: count events: %w", err)
	}
	if ev.N == 0 || ev.N < int64(max) {
		return 0, false, nil
	}
	return ev.Oldest.Add(s.cfg.RateWindow).Sub(now), true, nil
}

func (s *Service) platformEventAdd(ctx context.Context, q *authdb.Queries, now time.Time, bucket, key string) error {
	if key == "" {
		return nil
	}
	if err := q.AddPlatformRateEvent(ctx, authdb.AddPlatformRateEventParams{Bucket: bucket, Key: key, CreatedAt: now}); err != nil {
		return fmt.Errorf("auth: record event: %w", err)
	}
	if err := q.TrimPlatformRateEvents(ctx, authdb.TrimPlatformRateEventsParams{Bucket: bucket, Key: key, Before: now.Add(-s.cfg.RateWindow)}); err != nil {
		return fmt.Errorf("auth: trim events: %w", err)
	}
	return nil
}

// NewAccountService is a service that can only create platform accounts: no codes, no sessions. The command line of
// the server uses it, where sign in is not running.
func NewAccountService(pool *db.Pool, log *slog.Logger) (*Service, error) {
	if pool == nil || log == nil {
		return nil, errors.New("auth: pool and logger are required")
	}
	return &Service{db: pool, cfg: Config{}.withDefaults(), log: log, Now: time.Now}, nil
}

// PlatformLogin checks email and password of a platform user. It never returns a session, only the second step.
func (s *Service) PlatformLogin(ctx context.Context, email, password string, m Meta) (MFAChallenge, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	var (
		out    MFAChallenge
		result error
	)
	err := s.platformTx(ctx, func(ctx context.Context, tx pgx.Tx, q *authdb.Queries) error {
		now := s.Now()
		if err := s.endImpersonations(ctx, q, now, endFilter{reason: "expired", onlyExpired: true}); err != nil {
			return err
		}
		for _, c := range []struct {
			bucket, key string
			max         int
		}{{"login_fail_email", email, s.cfg.StaffFailPerEmail}, {"login_fail_ip", m.IP, s.cfg.StaffFailPerIP}} {
			wait, limited, err := s.platformLimited(ctx, q, now, c.bucket, c.key, c.max)
			if err != nil {
				return err
			}
			if limited {
				result = &RateLimitedError{RetryAfter: wait}
				return platformAudit(ctx, q, now, platformEvent{action: "platform_login_blocked", ip: m.IP, detail: map[string]any{"reason": "rate_limited"}})
			}
		}
		u, err := q.GetPlatformForLogin(ctx, email)
		found := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("auth: load platform user: %w", err)
		}
		valid := false
		if found {
			valid = VerifyPassword(password, u.PasswordHash)
		} else {
			burnPassword(password)
		}
		if !valid || !u.Active {
			result = ErrInvalidCredentials
			if err := s.platformEventAdd(ctx, q, now, "login_fail_email", email); err != nil {
				return err
			}
			if err := s.platformEventAdd(ctx, q, now, "login_fail_ip", m.IP); err != nil {
				return err
			}
			return platformAudit(ctx, q, now, platformEvent{actorID: u.ID, action: "platform_login_failed", ip: m.IP, detail: map[string]any{"email": email}})
		}
		if s.cfg.Keys == nil {
			result = ErrMFAUnavailable
			return platformAudit(ctx, q, now, platformEvent{actorID: u.ID, action: "platform_login_blocked", ip: m.IP, detail: map[string]any{"reason": "two_factor_unavailable"}})
		}
		purpose, status := purposeEnroll, MFAEnrollmentRequired
		row, err := q.GetPlatformTOTP(ctx, u.ID)
		switch {
		case err == nil && row.ConfirmedAt != nil:
			purpose, status = purposeVerify, MFARequired
		case err != nil && !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("auth: load totp: %w", err)
		}
		token, hash, err := newToken(platformMFAPrefix)
		if err != nil {
			return err
		}
		exp := now.Add(s.cfg.MFAChallengeTTL)
		if err := q.CreatePlatformMFAChallenge(ctx, authdb.CreatePlatformMFAChallengeParams{
			StaffID: u.ID, TokenHash: hash, Purpose: purpose, ExpiresAt: exp, Ip: m.IP, Now: now}); err != nil {
			return fmt.Errorf("auth: create challenge: %w", err)
		}
		out = MFAChallenge{Status: status, Token: token, ExpiresAt: exp}
		return platformAudit(ctx, q, now, platformEvent{actorID: u.ID, action: "platform_login_password_ok", ip: m.IP, detail: map[string]any{"next": status}})
	})
	if err != nil {
		return MFAChallenge{}, err
	}
	return out, result
}

// loadPlatformChallenge locks a live challenge of the given purpose and reads its user.
func (s *Service) loadPlatformChallenge(ctx context.Context, q *authdb.Queries, now time.Time, token, purpose string) (authdb.GetPlatformMFAChallengeForUpdateRow, authdb.GetPlatformIdentityRow, error) {
	var none authdb.GetPlatformIdentityRow
	if !strings.HasPrefix(token, platformMFAPrefix) {
		return authdb.GetPlatformMFAChallengeForUpdateRow{}, none, ErrUnauthorized
	}
	c, err := q.GetPlatformMFAChallengeForUpdate(ctx, authdb.GetPlatformMFAChallengeForUpdateParams{TokenHash: hashToken(token), Now: now})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && c.Purpose != purpose) {
		return c, none, ErrUnauthorized
	}
	if err != nil {
		return c, none, fmt.Errorf("auth: load challenge: %w", err)
	}
	id, err := q.GetPlatformIdentity(ctx, c.StaffID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && !id.Active) {
		return c, none, ErrUnauthorized
	}
	if err != nil {
		return c, none, fmt.Errorf("auth: load platform user: %w", err)
	}
	return c, id, nil
}

// platformCodeLimited applies the wrong code limits of a platform user.
func (s *Service) platformCodeLimited(ctx context.Context, q *authdb.Queries, now time.Time, staffUUID string, m Meta) (error, error) {
	for _, c := range []struct {
		bucket, key string
		max         int
	}{{"totp_fail_staff", staffUUID, s.cfg.TOTPFailPerStaff}, {"totp_fail_ip", m.IP, s.cfg.TOTPFailPerIP}} {
		wait, limited, err := s.platformLimited(ctx, q, now, c.bucket, c.key, c.max)
		if err != nil {
			return nil, err
		}
		if limited {
			return &RateLimitedError{RetryAfter: wait}, nil
		}
	}
	return nil, nil
}

func (s *Service) platformCodeFailure(ctx context.Context, q *authdb.Queries, now time.Time, staffID int64, staffUUID, how string, m Meta) error {
	if err := s.platformEventAdd(ctx, q, now, "totp_fail_staff", staffUUID); err != nil {
		return err
	}
	if err := s.platformEventAdd(ctx, q, now, "totp_fail_ip", m.IP); err != nil {
		return err
	}
	return platformAudit(ctx, q, now, platformEvent{actorID: staffID, action: "platform_totp_failed", ip: m.IP, detail: map[string]any{"how": how}})
}

func platformTOTPAAD(staffID int64) []byte { return []byte(fmt.Sprintf("platform-totp|%d", staffID)) }

func (s *Service) openPlatformSecret(staffID int64, row authdb.GetPlatformTOTPRow) ([]byte, error) {
	if s.cfg.Keys == nil {
		return nil, ErrMFAUnavailable
	}
	secret, err := s.cfg.Keys.Open(secretbox.Sealed{KeyID: row.KeyID, WrappedDEK: row.WrappedDek, Ciphertext: row.Ciphertext}, platformTOTPAAD(staffID))
	if err != nil {
		return nil, fmt.Errorf("auth: open totp secret: %w", err)
	}
	return secret, nil
}

// checkPlatformCode checks an authenticator code, or a recovery code when recovery is set, of an enrolled user. A
// time step is accepted once.
func (s *Service) checkPlatformCode(ctx context.Context, q *authdb.Queries, now time.Time, staffID int64, code, recovery string) (bool, error) {
	row, err := q.GetPlatformTOTP(ctx, staffID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.ConfirmedAt == nil) {
		return false, ErrNotEnrolled
	}
	if err != nil {
		return false, fmt.Errorf("auth: load totp: %w", err)
	}
	if recovery != "" {
		n, err := q.UsePlatformRecoveryCode(ctx, authdb.UsePlatformRecoveryCodeParams{
			StaffID: staffID, CodeHash: recoveryHash(s.cfg.Secret, 0, staffID, recovery), Now: now})
		if err != nil {
			return false, fmt.Errorf("auth: use recovery code: %w", err)
		}
		return n == 1, nil
	}
	secret, err := s.openPlatformSecret(staffID, row)
	if err != nil {
		return false, err
	}
	step, ok := matchTOTP(secret, now, code, row.LastStep)
	if !ok {
		return false, nil
	}
	n, err := q.AdvancePlatformTOTPStep(ctx, authdb.AdvancePlatformTOTPStepParams{StaffID: staffID, Step: step})
	if err != nil {
		return false, fmt.Errorf("auth: advance totp: %w", err)
	}
	return n == 1, nil
}

// openPlatformSession inserts a session and returns its token.
func (s *Service) openPlatformSession(ctx context.Context, q *authdb.Queries, now time.Time, staffID int64, id authdb.GetPlatformIdentityRow, m Meta) (PlatformTokens, error) {
	access, hash, err := newToken(platformPrefix)
	if err != nil {
		return PlatformTokens{}, err
	}
	ua := truncate(m.UserAgent, 300)
	exp := now.Add(s.cfg.PlatformSessionTTL)
	if err := q.CreatePlatformSession(ctx, authdb.CreatePlatformSessionParams{
		StaffID: staffID, AccessHash: hash, ExpiresAt: exp, Ip: m.IP, UserAgent: &ua, Now: now}); err != nil {
		return PlatformTokens{}, fmt.Errorf("auth: create session: %w", err)
	}
	return PlatformTokens{TokenType: "Bearer", AccessToken: access, AccessExpiresAt: exp, Role: id.PlatformRole, UUID: id.Uuid,
		PasswordChangeRequired: id.ResetPending}, nil
}

// countAttempt burns one try of a challenge and consumes it after the last one.
func (s *Service) countPlatformAttempt(ctx context.Context, q *authdb.Queries, now time.Time, id int64, attempts int16) error {
	attempts++
	var consumed *time.Time
	if attempts >= s.cfg.MFAMaxAttempts {
		consumed = &now
	}
	if err := q.CountPlatformMFAAttempt(ctx, authdb.CountPlatformMFAAttemptParams{ID: id, Attempts: attempts, ConsumedAt: consumed}); err != nil {
		return fmt.Errorf("auth: count attempt: %w", err)
	}
	return nil
}

// PlatformVerifyMFA completes a sign in with an authenticator code or a recovery code.
func (s *Service) PlatformVerifyMFA(ctx context.Context, mfaToken, code, recovery string, m Meta) (PlatformTokens, error) {
	var (
		out    PlatformTokens
		result error
	)
	err := s.platformTx(ctx, func(ctx context.Context, tx pgx.Tx, q *authdb.Queries) error {
		now := s.Now()
		ch, id, err := s.loadPlatformChallenge(ctx, q, now, mfaToken, purposeVerify)
		if errors.Is(err, ErrUnauthorized) {
			result = err
			return nil
		}
		if err != nil {
			return err
		}
		if rl, err := s.platformCodeLimited(ctx, q, now, id.Uuid, m); err != nil {
			return err
		} else if rl != nil {
			result = rl
			return platformAudit(ctx, q, now, platformEvent{actorID: ch.StaffID, action: "platform_totp_blocked", ip: m.IP})
		}
		passed, err := s.checkPlatformCode(ctx, q, now, ch.StaffID, code, recovery)
		if errors.Is(err, ErrNotEnrolled) {
			result = ErrUnauthorized
			return nil
		}
		if err != nil {
			return err
		}
		how := "totp"
		if recovery != "" {
			how = "recovery"
		}
		if !passed {
			result = ErrInvalidCode
			if err := s.countPlatformAttempt(ctx, q, now, ch.ID, ch.Attempts); err != nil {
				return err
			}
			return s.platformCodeFailure(ctx, q, now, ch.StaffID, id.Uuid, how, m)
		}
		if err := s.countPlatformAttempt(ctx, q, now, ch.ID, s.cfg.MFAMaxAttempts); err != nil { // consume
			return err
		}
		if out, err = s.openPlatformSession(ctx, q, now, ch.StaffID, id, m); err != nil {
			return err
		}
		return platformAudit(ctx, q, now, platformEvent{actorID: ch.StaffID, action: "platform_login", ip: m.IP, detail: map[string]any{"role": id.PlatformRole, "second_factor": how}})
	})
	if err != nil {
		return PlatformTokens{}, err
	}
	if result != nil {
		return PlatformTokens{}, result
	}
	return out, nil
}

// PlatformBeginEnrollment returns a new authenticator secret for a user who has none yet.
func (s *Service) PlatformBeginEnrollment(ctx context.Context, mfaToken string, m Meta) (Enrollment, error) {
	if s.cfg.Keys == nil {
		return Enrollment{}, ErrMFAUnavailable
	}
	var out Enrollment
	err := s.platformTx(ctx, func(ctx context.Context, tx pgx.Tx, q *authdb.Queries) error {
		now := s.Now()
		ch, id, err := s.loadPlatformChallenge(ctx, q, now, mfaToken, purposeEnroll)
		if err != nil {
			return err
		}
		secret, err := newTOTPSecret()
		if err != nil {
			return err
		}
		sealed, err := s.cfg.Keys.Seal(secret, platformTOTPAAD(ch.StaffID))
		if err != nil {
			return fmt.Errorf("auth: seal totp secret: %w", err)
		}
		n, err := q.UpsertPendingPlatformTOTP(ctx, authdb.UpsertPendingPlatformTOTPParams{
			StaffID: ch.StaffID, KeyID: sealed.KeyID, WrappedDek: sealed.WrappedDEK, Ciphertext: sealed.Ciphertext, Now: now})
		if err != nil {
			return fmt.Errorf("auth: save totp secret: %w", err)
		}
		if n == 0 {
			return ErrAlreadyEnrolled
		}
		out = Enrollment{Secret: b32.EncodeToString(secret), OTPAuthURI: otpauthURI(s.cfg.TOTPIssuer, id.Email, secret)}
		return platformAudit(ctx, q, now, platformEvent{actorID: ch.StaffID, action: "platform_totp_setup_started", ip: m.IP})
	})
	return out, err
}

// PlatformConfirmEnrollment checks the first code, turns two factor on and opens the session.
func (s *Service) PlatformConfirmEnrollment(ctx context.Context, mfaToken, code string, m Meta) (PlatformTokens, error) {
	var (
		out    PlatformTokens
		result error
	)
	err := s.platformTx(ctx, func(ctx context.Context, tx pgx.Tx, q *authdb.Queries) error {
		now := s.Now()
		ch, id, err := s.loadPlatformChallenge(ctx, q, now, mfaToken, purposeEnroll)
		if errors.Is(err, ErrUnauthorized) {
			result = err
			return nil
		}
		if err != nil {
			return err
		}
		row, err := q.GetPlatformTOTP(ctx, ch.StaffID)
		if errors.Is(err, pgx.ErrNoRows) {
			result = ErrNotEnrolled
			return nil
		}
		if err != nil {
			return fmt.Errorf("auth: load totp: %w", err)
		}
		if row.ConfirmedAt != nil {
			result = ErrAlreadyEnrolled
			return nil
		}
		if rl, err := s.platformCodeLimited(ctx, q, now, id.Uuid, m); err != nil {
			return err
		} else if rl != nil {
			result = rl
			return platformAudit(ctx, q, now, platformEvent{actorID: ch.StaffID, action: "platform_totp_blocked", ip: m.IP})
		}
		secret, err := s.openPlatformSecret(ch.StaffID, row)
		if err != nil {
			return err
		}
		step, ok := matchTOTP(secret, now, code, 0)
		if !ok {
			result = ErrInvalidCode
			if err := s.countPlatformAttempt(ctx, q, now, ch.ID, ch.Attempts); err != nil {
				return err
			}
			return s.platformCodeFailure(ctx, q, now, ch.StaffID, id.Uuid, "totp", m)
		}
		if _, err := q.ConfirmPlatformTOTP(ctx, authdb.ConfirmPlatformTOTPParams{StaffID: ch.StaffID, Now: now, Step: step}); err != nil {
			return fmt.Errorf("auth: confirm totp: %w", err)
		}
		codes, err := newRecoveryCodes(recoveryCodeN)
		if err != nil {
			return err
		}
		for _, c := range codes {
			if err := q.InsertPlatformRecoveryCode(ctx, authdb.InsertPlatformRecoveryCodeParams{
				StaffID: ch.StaffID, CodeHash: recoveryHash(s.cfg.Secret, 0, ch.StaffID, c), Now: now}); err != nil {
				return fmt.Errorf("auth: save recovery code: %w", err)
			}
		}
		if err := s.countPlatformAttempt(ctx, q, now, ch.ID, s.cfg.MFAMaxAttempts); err != nil {
			return err
		}
		if out, err = s.openPlatformSession(ctx, q, now, ch.StaffID, id, m); err != nil {
			return err
		}
		out.RecoveryCodes = codes
		if err := platformAudit(ctx, q, now, platformEvent{actorID: ch.StaffID, action: "platform_totp_enabled", ip: m.IP}); err != nil {
			return err
		}
		return platformAudit(ctx, q, now, platformEvent{actorID: ch.StaffID, action: "platform_login", ip: m.IP, detail: map[string]any{"role": id.PlatformRole, "second_factor": "totp_enrolment"}})
	})
	if err != nil {
		return PlatformTokens{}, err
	}
	if result != nil {
		return PlatformTokens{}, result
	}
	return out, nil
}

// PlatformAuthenticate resolves a platform access token. Revoked, expired and deactivated fail. It also closes the
// impersonations that have run out, so their end reaches the audit trail without a job.
func (s *Service) PlatformAuthenticate(ctx context.Context, token string) (PlatformAdmin, error) {
	if !strings.HasPrefix(token, platformPrefix) {
		return PlatformAdmin{}, ErrUnauthorized
	}
	var (
		out    PlatformAdmin
		result error
	)
	err := s.platformTx(ctx, func(ctx context.Context, tx pgx.Tx, q *authdb.Queries) error {
		now := s.Now()
		if err := s.endImpersonations(ctx, q, now, endFilter{reason: "expired", onlyExpired: true}); err != nil {
			return err
		}
		r, err := q.GetPlatformSession(ctx, hashToken(token))
		if errors.Is(err, pgx.ErrNoRows) {
			result = ErrUnauthorized
			return nil
		}
		if err != nil {
			return fmt.Errorf("auth: load session: %w", err)
		}
		if r.RevokedAt != nil || !r.ExpiresAt.After(now) || !r.Active {
			result = ErrUnauthorized
			return nil
		}
		out = PlatformAdmin{StaffID: r.StaffID, UUID: r.StaffUuid, Email: r.Email, Role: r.PlatformRole,
			SessionID: r.ID, SessionUUID: r.Uuid, ReverifiedAt: r.ReverifiedAt, PasswordChangeRequired: r.ResetPending}
		return nil
	})
	if err != nil {
		return PlatformAdmin{}, err
	}
	return out, result
}

// Fresh reports whether a's authenticator code was entered again recently enough for a sensitive action.
func (s *Service) Fresh(a PlatformAdmin) bool {
	return a.ReverifiedAt != nil && s.Now().Sub(*a.ReverifiedAt) < s.cfg.ReverifyTTL
}

// PlatformReverify takes a current authenticator code again. Recovery codes do not count.
func (s *Service) PlatformReverify(ctx context.Context, a PlatformAdmin, code string, m Meta) (until time.Time, err error) {
	var result error
	err = s.platformTx(ctx, func(ctx context.Context, tx pgx.Tx, q *authdb.Queries) error {
		now := s.Now()
		if rl, err := s.platformCodeLimited(ctx, q, now, a.UUID, m); err != nil {
			return err
		} else if rl != nil {
			result = rl
			return platformAudit(ctx, q, now, platformEvent{actorID: a.StaffID, action: "platform_totp_blocked", ip: m.IP})
		}
		passed, err := s.checkPlatformCode(ctx, q, now, a.StaffID, code, "")
		if err != nil {
			return err
		}
		if !passed {
			result = ErrInvalidCode
			return s.platformCodeFailure(ctx, q, now, a.StaffID, a.UUID, "reverify", m)
		}
		if err := q.SetPlatformSessionReverified(ctx, authdb.SetPlatformSessionReverifiedParams{ID: a.SessionID, Now: now}); err != nil {
			return fmt.Errorf("auth: reverify: %w", err)
		}
		until = now.Add(s.cfg.ReverifyTTL)
		return platformAudit(ctx, q, now, platformEvent{actorID: a.StaffID, action: "platform_reverified", ip: m.IP})
	})
	if err != nil {
		return time.Time{}, err
	}
	return until, result
}

// PlatformLogout revokes the caller's session and ends the impersonations it started.
func (s *Service) PlatformLogout(ctx context.Context, a PlatformAdmin, m Meta) error {
	return s.platformTx(ctx, func(ctx context.Context, tx pgx.Tx, q *authdb.Queries) error {
		now := s.Now()
		if _, err := q.RevokePlatformSessions(ctx, authdb.RevokePlatformSessionsParams{StaffID: a.StaffID, SessionID: a.SessionID, Now: now, Reason: "logout"}); err != nil {
			return fmt.Errorf("auth: revoke: %w", err)
		}
		if err := s.endImpersonations(ctx, q, now, endFilter{sessionID: a.SessionID, reason: "platform_logout", ip: m.IP}); err != nil {
			return err
		}
		return platformAudit(ctx, q, now, platformEvent{actorID: a.StaffID, action: "platform_logout", ip: m.IP})
	})
}

// PlatformAccounts lists the platform users.
func (s *Service) PlatformAccounts(ctx context.Context, after string, limit int) ([]PlatformAccount, error) {
	out := []PlatformAccount{}
	err := s.platformTx(ctx, func(ctx context.Context, tx pgx.Tx, q *authdb.Queries) error {
		rows, err := q.ListPlatformAdmins(ctx, authdb.ListPlatformAdminsParams{AfterUuid: after, MaxRows: int32(limit)})
		if err != nil {
			return fmt.Errorf("auth: list platform users: %w", err)
		}
		for _, r := range rows {
			out = append(out, PlatformAccount{UUID: r.Uuid, Email: r.Email, Role: r.PlatformRole, Active: r.Active, TwoFactor: r.TwoFactor, CreatedAt: r.CreatedAt})
		}
		return nil
	})
	return out, err
}

// emailAccounts counts the accounts of one address, on the platform and in shops. It first locks the address until the
// transaction ends: a platform row and a shop row never collide on a unique index, so whoever adds one after counting
// must be the only one doing so.
func emailAccounts(ctx context.Context, q *authdb.Queries, email string) (authdb.CountStaffByEmailRow, error) {
	var none authdb.CountStaffByEmailRow
	email = strings.ToLower(email)
	if err := q.AcquireRateLock(ctx, "staff_email|"+email); err != nil {
		return none, fmt.Errorf("auth: email lock: %w", err)
	}
	if err := q.SetStaffEmailLookup(ctx, email); err != nil {
		return none, fmt.Errorf("auth: email lookup: %w", err)
	}
	n, err := q.CountStaffByEmail(ctx, email)
	if err != nil {
		return none, fmt.Errorf("auth: email lookup: %w", err)
	}
	if err := q.SetStaffEmailLookup(ctx, ""); err != nil {
		return none, fmt.Errorf("auth: email lookup: %w", err)
	}
	return n, nil
}

// CreatePlatformAccount adds a platform user and audits it. by is the creating platform user, nil for the command
// line of the server. The address must not belong to any shop's staff.
func (s *Service) CreatePlatformAccount(ctx context.Context, by *PlatformAdmin, email, role, password string, m Meta) (PlatformAccount, error) {
	email, err := ParseStaffEmail(email)
	if err != nil {
		return PlatformAccount{}, err
	}
	if role != PlatformSupport && role != PlatformGod {
		return PlatformAccount{}, ErrPlatformRole
	}
	hash, err := HashPassword(password)
	if err != nil {
		return PlatformAccount{}, err
	}
	out := PlatformAccount{Email: email, Role: role, Active: true}
	err = s.platformTx(ctx, func(ctx context.Context, tx pgx.Tx, q *authdb.Queries) error {
		now := s.Now()
		n, err := emailAccounts(ctx, q, email)
		if err != nil {
			return err
		}
		if n.Platform > 0 {
			return ErrPlatformTaken
		}
		if n.Tenant > 0 {
			return ErrShopAccount
		}
		r, err := q.InsertPlatformAdmin(ctx, authdb.InsertPlatformAdminParams{Email: email, PlatformRole: role, PasswordHash: hash})
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return ErrPlatformTaken
		}
		if err != nil {
			return fmt.Errorf("auth: insert platform user: %w", err)
		}
		out.UUID, out.CreatedAt = r.Uuid, r.CreatedAt
		e := platformEvent{actorType: db.ActorSystem, action: "platform_admin_created", entity: "staff_user", entityID: r.ID,
			ip: m.IP, detail: map[string]any{"email": email, "role": role}}
		if by != nil {
			e.actorType, e.actorID = db.OperatorPlatform, by.StaffID
		}
		return platformAudit(ctx, q, now, e)
	})
	if err != nil {
		return PlatformAccount{}, err
	}
	return out, nil
}

// SetPlatformAccountActive turns another platform user's account on or off. Turning it off revokes their sessions
// and ends their impersonations at once.
func (s *Service) SetPlatformAccountActive(ctx context.Context, by PlatformAdmin, accountUUID string, active bool, m Meta) error {
	if accountUUID == by.UUID {
		return ErrSelf
	}
	if !validUUID(accountUUID) {
		return ErrNotFound
	}
	return s.platformTx(ctx, func(ctx context.Context, tx pgx.Tx, q *authdb.Queries) error {
		now := s.Now()
		r, err := q.SetPlatformAdminActive(ctx, authdb.SetPlatformAdminActiveParams{AdminUuid: accountUUID, Active: active})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("auth: set platform user: %w", err)
		}
		if !active {
			if _, err := q.RevokePlatformSessions(ctx, authdb.RevokePlatformSessionsParams{StaffID: r.ID, Now: now, Reason: "deactivated"}); err != nil {
				return fmt.Errorf("auth: revoke: %w", err)
			}
			if err := s.endImpersonations(ctx, q, now, endFilter{staffID: r.ID, reason: "account_deactivated", ip: m.IP}); err != nil {
				return err
			}
		}
		return platformAudit(ctx, q, now, platformEvent{actorID: by.StaffID, action: "platform_admin_updated", entity: "staff_user", entityID: r.ID,
			ip: m.IP, detail: map[string]any{"active": active}})
	})
}
