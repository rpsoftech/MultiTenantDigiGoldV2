package auth

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
)

// Second factor for staff: an authenticator app code (TOTP) with recovery codes.
//
//	login (password ok) -> MFAChallenge "required"            -> VerifyStaffMFA          -> session
//	                    -> MFAChallenge "enrollment_required" -> BeginEnrollmentByChallenge, ConfirmEnrollmentByChallenge -> session
//	signed in staff     -> BeginEnrollment, ConfirmEnrollment, NewRecoveryCodes
//
// The secret is sealed with the master keys and only ever shown once, at the start of enrolment. Recovery codes are
// kept as keyed hashes and shown once. A code, a secret or a token never reaches a log or an audit row.

// Purposes of a challenge.
const (
	purposeVerify = "verify"
	purposeEnroll = "enroll"
)

// MFA statuses a login can answer with.
const (
	MFARequired           = "required"
	MFAEnrollmentRequired = "enrollment_required"
)

const mfaPrefix = "dgm_"

// MFAChallenge is the answer to a correct password when a second step is needed.
type MFAChallenge struct {
	Status    string    `json:"status"`
	Token     string    `json:"token"`
	ExpiresAt time.Time `json:"expires_at"`
}

// Enrollment is what starting two factor returns. The secret is shown here and never again.
type Enrollment struct {
	Secret     string `json:"secret"`      // base32, for typing into an authenticator app
	OTPAuthURI string `json:"otpauth_uri"` // for the QR code
}

func (s *Service) totpRequired(role string) bool {
	return slices.Contains(s.cfg.TOTPRequiredRoles, role)
}

func totpAAD(tenantID, staffID int64) []byte {
	return []byte(fmt.Sprintf("staff-totp|%d|%d", tenantID, staffID))
}

// secondStep decides what follows a correct password: nothing (nil), a code, or enrolment.
func (s *Service) secondStep(ctx context.Context, tx pgx.Tx, now time.Time, tenantID, staffID int64, role string, m Meta) (*MFAChallenge, error) {
	enrolled := false
	row, err := authdb.New(tx).GetStaffTOTP(ctx, authdb.GetStaffTOTPParams{TenantID: tenantID, StaffID: staffID})
	switch {
	case err == nil:
		enrolled = row.ConfirmedAt != nil
	case !errors.Is(err, pgx.ErrNoRows):
		return nil, fmt.Errorf("auth: load totp: %w", err)
	}
	var purpose, status string
	switch {
	case enrolled:
		if s.cfg.Keys == nil {
			return nil, ErrMFAUnavailable
		}
		purpose, status = purposeVerify, MFARequired
	case s.totpRequired(role):
		if s.cfg.Keys == nil {
			return nil, ErrMFAUnavailable
		}
		purpose, status = purposeEnroll, MFAEnrollmentRequired
	default:
		return nil, nil
	}
	token, hash, err := newToken(mfaPrefix)
	if err != nil {
		return nil, err
	}
	exp := now.Add(s.cfg.MFAChallengeTTL)
	if err := authdb.New(tx).CreateMFAChallenge(ctx, authdb.CreateMFAChallengeParams{
		TenantID: tenantID, StaffID: staffID, TokenHash: hash, Purpose: purpose, ExpiresAt: exp, Ip: m.IP, Now: now}); err != nil {
		return nil, fmt.Errorf("auth: create challenge: %w", err)
	}
	return &MFAChallenge{Status: status, Token: token, ExpiresAt: exp}, nil
}

// challengeRow is a live challenge, locked for the rest of the transaction.
type challengeRow struct {
	id, staffID int64
	attempts    int16
}

func (s *Service) loadChallenge(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time, token, purpose string) (challengeRow, error) {
	if len(token) <= len(mfaPrefix) || token[:len(mfaPrefix)] != mfaPrefix {
		return challengeRow{}, ErrUnauthorized
	}
	c, err := authdb.New(tx).GetMFAChallengeForUpdate(ctx, authdb.GetMFAChallengeForUpdateParams{TenantID: tenantID, TokenHash: hashToken(token), Now: now})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && c.Purpose != purpose) {
		return challengeRow{}, ErrUnauthorized
	}
	if err != nil {
		return challengeRow{}, fmt.Errorf("auth: load challenge: %w", err)
	}
	return challengeRow{id: c.ID, staffID: c.StaffID, attempts: c.Attempts}, nil
}

// codeLimited applies the failed code limits, per staff member and per client address.
func (s *Service) codeLimited(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time, staffUUID string, m Meta) (error, error) {
	for _, c := range []struct {
		bucket, key string
		max         int
	}{
		{"totp_fail_staff", staffUUID, s.cfg.TOTPFailPerStaff},
		{"totp_fail_ip", m.IP, s.cfg.TOTPFailPerIP},
	} {
		wait, limited, err := s.limited(ctx, tx, tenantID, now, c.bucket, c.key, c.max)
		if err != nil {
			return nil, err
		}
		if limited {
			return &RateLimitedError{RetryAfter: wait}, nil
		}
	}
	return nil, nil
}

// recordCodeFailure counts a wrong code and audits it. Neither the code nor the secret is recorded.
func (s *Service) recordCodeFailure(ctx context.Context, tx pgx.Tx, now time.Time, tenantID, staffID int64, staffUUID, how string, m Meta) error {
	if err := s.addEvent(ctx, tx, tenantID, now, "totp_fail_staff", staffUUID); err != nil {
		return err
	}
	if err := s.addEvent(ctx, tx, tenantID, now, "totp_fail_ip", m.IP); err != nil {
		return err
	}
	return s.audit(ctx, tx, now, tenantID, SubjectStaff, &staffID, "staff_totp_failed", nil, m.IP, map[string]any{"how": how})
}

func (s *Service) openSecret(tenantID, staffID int64, row authdb.GetStaffTOTPRow) ([]byte, error) {
	if s.cfg.Keys == nil {
		return nil, ErrMFAUnavailable
	}
	secret, err := s.cfg.Keys.Open(secretbox.Sealed{KeyID: row.KeyID, WrappedDEK: row.WrappedDek, Ciphertext: row.Ciphertext}, totpAAD(tenantID, staffID))
	if err != nil {
		return nil, fmt.Errorf("auth: open totp secret: %w", err)
	}
	return secret, nil
}

// checkCode checks a TOTP code (or a recovery code when recovery is set) of an enrolled staff member. A TOTP step
// is accepted once. It reports how the check passed: "totp" or "recovery".
func (s *Service) checkCode(ctx context.Context, tx pgx.Tx, now time.Time, tenantID, staffID int64, code, recovery string) (string, bool, error) {
	q := authdb.New(tx)
	row, err := q.GetStaffTOTP(ctx, authdb.GetStaffTOTPParams{TenantID: tenantID, StaffID: staffID})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && row.ConfirmedAt == nil) {
		return "", false, ErrNotEnrolled
	}
	if err != nil {
		return "", false, fmt.Errorf("auth: load totp: %w", err)
	}
	if recovery != "" {
		n, err := q.UseStaffRecoveryCode(ctx, authdb.UseStaffRecoveryCodeParams{
			TenantID: tenantID, StaffID: staffID, CodeHash: recoveryHash(s.cfg.Secret, tenantID, staffID, recovery), Now: now})
		if err != nil {
			return "", false, fmt.Errorf("auth: use recovery code: %w", err)
		}
		return "recovery", n == 1, nil
	}
	secret, err := s.openSecret(tenantID, staffID, authdb.GetStaffTOTPRow(row))
	if err != nil {
		return "", false, err
	}
	step, ok := matchTOTP(secret, now, code, row.LastStep)
	if !ok {
		return "totp", false, nil
	}
	n, err := q.AdvanceStaffTOTPStep(ctx, authdb.AdvanceStaffTOTPStepParams{TenantID: tenantID, StaffID: staffID, Step: step})
	if err != nil {
		return "", false, fmt.Errorf("auth: advance totp: %w", err)
	}
	return "totp", n == 1, nil
}

// VerifyStaffMFA completes a login with an authenticator code or a recovery code.
func (s *Service) VerifyStaffMFA(ctx context.Context, mfaToken, code, recovery string, m Meta) (Tokens, error) {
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
		ch, err := s.loadChallenge(ctx, tx, tenantID, now, mfaToken, purposeVerify)
		if err != nil {
			result = err
			return nil
		}
		id, err := authdb.New(tx).GetStaffIdentity(ctx, authdb.GetStaffIdentityParams{TenantID: tenantID, ID: ch.staffID})
		if err != nil || !id.Active {
			result = ErrUnauthorized
			return nil
		}
		if rl, err := s.codeLimited(ctx, tx, tenantID, now, id.Uuid, m); err != nil {
			return err
		} else if rl != nil {
			result = rl
			return s.audit(ctx, tx, now, tenantID, SubjectStaff, &ch.staffID, "staff_totp_blocked", nil, m.IP, map[string]any{"reason": "rate_limited"})
		}
		how, passed, err := s.checkCode(ctx, tx, now, tenantID, ch.staffID, code, recovery)
		if err != nil {
			if errors.Is(err, ErrNotEnrolled) {
				result = ErrUnauthorized
				return nil
			}
			return err
		}
		if !passed {
			result = ErrInvalidCode
			attempts := ch.attempts + 1
			var consumed *time.Time
			if attempts >= s.cfg.MFAMaxAttempts {
				consumed = &now // out of tries: sign in with the password again
			}
			if err := authdb.New(tx).CountMFAAttempt(ctx, authdb.CountMFAAttemptParams{ID: ch.id, Attempts: attempts, ConsumedAt: consumed}); err != nil {
				return fmt.Errorf("auth: count attempt: %w", err)
			}
			return s.recordCodeFailure(ctx, tx, now, tenantID, ch.staffID, id.Uuid, how, m)
		}
		if err := authdb.New(tx).ConsumeMFAChallenge(ctx, authdb.ConsumeMFAChallengeParams{ID: ch.id, Now: now}); err != nil {
			return fmt.Errorf("auth: consume challenge: %w", err)
		}
		role := id.Role
		out, err = s.openSession(ctx, tx, now, tenantID, Subject{Type: SubjectStaff, UUID: id.Uuid, Role: &role}, ch.staffID, 0, s.cfg.StaffRefreshTTL, m)
		if err != nil {
			return err
		}
		if how == "recovery" {
			if err := s.audit(ctx, tx, now, tenantID, SubjectStaff, &ch.staffID, "staff_recovery_code_used", nil, m.IP, nil); err != nil {
				return err
			}
		}
		return s.audit(ctx, tx, now, tenantID, SubjectStaff, &ch.staffID, "staff_login", nil, m.IP, map[string]any{"role": role, "second_factor": how})
	})
	if err != nil {
		return Tokens{}, err
	}
	if result != nil {
		return Tokens{}, result
	}
	return out, nil
}

// beginEnrollment makes a pending secret and returns it. It refuses when two factor is already confirmed.
func (s *Service) beginEnrollment(ctx context.Context, tx pgx.Tx, now time.Time, tenantID, staffID int64, m Meta) (Enrollment, error) {
	if s.cfg.Keys == nil {
		return Enrollment{}, ErrMFAUnavailable
	}
	id, err := authdb.New(tx).GetStaffIdentity(ctx, authdb.GetStaffIdentityParams{TenantID: tenantID, ID: staffID})
	if err != nil || !id.Active {
		return Enrollment{}, ErrUnauthorized
	}
	secret, err := newTOTPSecret()
	if err != nil {
		return Enrollment{}, err
	}
	sealed, err := s.cfg.Keys.Seal(secret, totpAAD(tenantID, staffID))
	if err != nil {
		return Enrollment{}, fmt.Errorf("auth: seal totp secret: %w", err)
	}
	n, err := authdb.New(tx).UpsertPendingTOTP(ctx, authdb.UpsertPendingTOTPParams{
		TenantID: tenantID, StaffID: staffID, KeyID: sealed.KeyID, WrappedDek: sealed.WrappedDEK, Ciphertext: sealed.Ciphertext, Now: now})
	if err != nil {
		return Enrollment{}, fmt.Errorf("auth: save totp secret: %w", err)
	}
	if n == 0 {
		return Enrollment{}, ErrAlreadyEnrolled
	}
	if err := s.audit(ctx, tx, now, tenantID, SubjectStaff, &staffID, "staff_totp_setup_started", nil, m.IP, nil); err != nil {
		return Enrollment{}, err
	}
	return Enrollment{Secret: b32.EncodeToString(secret), OTPAuthURI: otpauthURI(s.cfg.TOTPIssuer, id.Email, secret)}, nil
}

// confirmEnrollment checks the first code of a pending secret, turns two factor on and returns new recovery codes.
func (s *Service) confirmEnrollment(ctx context.Context, tx pgx.Tx, now time.Time, tenantID, staffID int64, code string, m Meta) ([]string, error) {
	q := authdb.New(tx)
	id, err := q.GetStaffIdentity(ctx, authdb.GetStaffIdentityParams{TenantID: tenantID, ID: staffID})
	if err != nil || !id.Active {
		return nil, ErrUnauthorized
	}
	row, err := q.GetStaffTOTP(ctx, authdb.GetStaffTOTPParams{TenantID: tenantID, StaffID: staffID})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrNotEnrolled
	}
	if err != nil {
		return nil, fmt.Errorf("auth: load totp: %w", err)
	}
	if row.ConfirmedAt != nil {
		return nil, ErrAlreadyEnrolled
	}
	if rl, err := s.codeLimited(ctx, tx, tenantID, now, id.Uuid, m); err != nil {
		return nil, err
	} else if rl != nil {
		return nil, rl
	}
	secret, err := s.openSecret(tenantID, staffID, authdb.GetStaffTOTPRow(row))
	if err != nil {
		return nil, err
	}
	step, ok := matchTOTP(secret, now, code, 0)
	if !ok {
		return nil, ErrInvalidCode
	}
	if _, err := q.ConfirmStaffTOTP(ctx, authdb.ConfirmStaffTOTPParams{TenantID: tenantID, StaffID: staffID, Now: now, Step: step}); err != nil {
		return nil, fmt.Errorf("auth: confirm totp: %w", err)
	}
	codes, err := s.replaceRecoveryCodes(ctx, tx, now, tenantID, staffID)
	if err != nil {
		return nil, err
	}
	if err := s.audit(ctx, tx, now, tenantID, SubjectStaff, &staffID, "staff_totp_enabled", nil, m.IP, nil); err != nil {
		return nil, err
	}
	return codes, nil
}

func (s *Service) replaceRecoveryCodes(ctx context.Context, tx pgx.Tx, now time.Time, tenantID, staffID int64) ([]string, error) {
	q := authdb.New(tx)
	if err := q.DeleteStaffRecoveryCodes(ctx, authdb.DeleteStaffRecoveryCodesParams{TenantID: tenantID, StaffID: staffID}); err != nil {
		return nil, fmt.Errorf("auth: clear recovery codes: %w", err)
	}
	codes, err := newRecoveryCodes(recoveryCodeN)
	if err != nil {
		return nil, err
	}
	for _, c := range codes {
		if err := q.InsertStaffRecoveryCode(ctx, authdb.InsertStaffRecoveryCodeParams{
			TenantID: tenantID, StaffID: staffID, CodeHash: recoveryHash(s.cfg.Secret, tenantID, staffID, c), Now: now}); err != nil {
			return nil, fmt.Errorf("auth: save recovery code: %w", err)
		}
	}
	return codes, nil
}

// BeginEnrollment starts two factor for a signed in staff member.
func (s *Service) BeginEnrollment(ctx context.Context, p Principal, m Meta) (Enrollment, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Enrollment{}, db.ErrNoTenant
	}
	var out Enrollment
	err := s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) (err error) {
		out, err = s.beginEnrollment(ctx, tx, s.Now(), tenantID, p.StaffID, m)
		return err
	})
	return out, err
}

// ConfirmEnrollment finishes two factor for a signed in staff member and returns the recovery codes, once.
func (s *Service) ConfirmEnrollment(ctx context.Context, p Principal, code string, m Meta) ([]string, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	var (
		codes  []string
		result error
	)
	err := s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) (err error) {
		now := s.Now()
		codes, err = s.confirmEnrollment(ctx, tx, now, tenantID, p.StaffID, code, m)
		return s.keepFailure(ctx, tx, now, tenantID, p.StaffID, m, err, &result)
	})
	if err != nil {
		return nil, err
	}
	return codes, result
}

// keepFailure turns a wrong code into a committed failure record: the attempt must count even though the request
// fails. Other errors roll the transaction back as usual.
func (s *Service) keepFailure(ctx context.Context, tx pgx.Tx, now time.Time, tenantID, staffID int64, m Meta, err error, result *error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, ErrInvalidCode):
		*result = err
		uuid := ""
		if id, e := authdb.New(tx).GetStaffIdentity(ctx, authdb.GetStaffIdentityParams{TenantID: tenantID, ID: staffID}); e == nil {
			uuid = id.Uuid
		}
		return s.recordCodeFailure(ctx, tx, now, tenantID, staffID, uuid, "totp", m)
	default:
		var rl *RateLimitedError
		if errors.As(err, &rl) {
			*result = err
			return s.audit(ctx, tx, now, tenantID, SubjectStaff, &staffID, "staff_totp_blocked", nil, m.IP, map[string]any{"reason": "rate_limited"})
		}
		return err
	}
}

// NewRecoveryCodes replaces the recovery codes of a signed in staff member after a current authenticator code.
func (s *Service) NewRecoveryCodes(ctx context.Context, p Principal, code string, m Meta) ([]string, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	var (
		codes  []string
		result error
	)
	err := s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.Now()
		id, err := authdb.New(tx).GetStaffIdentity(ctx, authdb.GetStaffIdentityParams{TenantID: tenantID, ID: p.StaffID})
		if err != nil {
			return ErrUnauthorized
		}
		if rl, err := s.codeLimited(ctx, tx, tenantID, now, id.Uuid, m); err != nil {
			return err
		} else if rl != nil {
			result = rl
			return s.audit(ctx, tx, now, tenantID, SubjectStaff, &p.StaffID, "staff_totp_blocked", nil, m.IP, map[string]any{"reason": "rate_limited"})
		}
		_, passed, err := s.checkCode(ctx, tx, now, tenantID, p.StaffID, code, "")
		if err != nil {
			return err
		}
		if !passed {
			result = ErrInvalidCode
			return s.recordCodeFailure(ctx, tx, now, tenantID, p.StaffID, id.Uuid, "totp", m)
		}
		if codes, err = s.replaceRecoveryCodes(ctx, tx, now, tenantID, p.StaffID); err != nil {
			return err
		}
		return s.audit(ctx, tx, now, tenantID, SubjectStaff, &p.StaffID, "staff_recovery_codes_renewed", nil, m.IP, nil)
	})
	if err != nil {
		return nil, err
	}
	return codes, result
}

// BeginEnrollmentByChallenge starts two factor for a login that must enrol before it gets a session.
func (s *Service) BeginEnrollmentByChallenge(ctx context.Context, mfaToken string, m Meta) (Enrollment, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Enrollment{}, db.ErrNoTenant
	}
	var out Enrollment
	err := s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.Now()
		ch, err := s.loadChallenge(ctx, tx, tenantID, now, mfaToken, purposeEnroll)
		if err != nil {
			return err
		}
		out, err = s.beginEnrollment(ctx, tx, now, tenantID, ch.staffID, m)
		return err
	})
	return out, err
}

// ConfirmEnrollmentByChallenge finishes enrolment, opens the session and returns the recovery codes, once.
func (s *Service) ConfirmEnrollmentByChallenge(ctx context.Context, mfaToken, code string, m Meta) (Tokens, error) {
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
		ch, err := s.loadChallenge(ctx, tx, tenantID, now, mfaToken, purposeEnroll)
		if err != nil {
			result = err
			return nil
		}
		codes, err := s.confirmEnrollment(ctx, tx, now, tenantID, ch.staffID, code, m)
		if err != nil {
			if kerr := s.keepFailure(ctx, tx, now, tenantID, ch.staffID, m, err, &result); kerr != nil {
				return kerr
			}
			if errors.Is(err, ErrInvalidCode) {
				attempts := ch.attempts + 1
				var consumed *time.Time
				if attempts >= s.cfg.MFAMaxAttempts {
					consumed = &now
				}
				return authdb.New(tx).CountMFAAttempt(ctx, authdb.CountMFAAttemptParams{ID: ch.id, Attempts: attempts, ConsumedAt: consumed})
			}
			return nil
		}
		id, err := authdb.New(tx).GetStaffIdentity(ctx, authdb.GetStaffIdentityParams{TenantID: tenantID, ID: ch.staffID})
		if err != nil {
			return ErrUnauthorized
		}
		if err := authdb.New(tx).ConsumeMFAChallenge(ctx, authdb.ConsumeMFAChallengeParams{ID: ch.id, Now: now}); err != nil {
			return fmt.Errorf("auth: consume challenge: %w", err)
		}
		role := id.Role
		out, err = s.openSession(ctx, tx, now, tenantID, Subject{Type: SubjectStaff, UUID: id.Uuid, Role: &role}, ch.staffID, 0, s.cfg.StaffRefreshTTL, m)
		if err != nil {
			return err
		}
		out.RecoveryCodes = codes
		return s.audit(ctx, tx, now, tenantID, SubjectStaff, &ch.staffID, "staff_login", nil, m.IP, map[string]any{"role": role, "second_factor": "totp_enrolment"})
	})
	if err != nil {
		return Tokens{}, err
	}
	if result != nil {
		return Tokens{}, result
	}
	return out, nil
}
