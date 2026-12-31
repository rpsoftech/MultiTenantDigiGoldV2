package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
)

// TypePasswordReset is the event that makes and emails a reset link. Its payload is the id of the request only.
const TypePasswordReset = "staff.password_reset_requested"

const (
	// passwordResetTTL is how long a link works, counted from the request.
	passwordResetTTL = 30 * time.Minute
	// passwordResetKeep is how long old requests are kept before a new one clears them away.
	passwordResetKeep = 24 * time.Hour
	resetPrefix       = "pr_"
)

// ErrInvalidReset is a reset token that is unknown, used, expired or no longer fits the account.
var ErrInvalidReset = errors.New("auth: invalid or expired reset link")

type passwordResetPayload struct {
	RequestID string `json:"request_id"`
}

// RequestPasswordReset records that someone asked for a reset link for email. It does the same work and gives the
// same answer whether or not the shop has such an account: the account is only looked up later, by the worker.
// host is the shop domain the request came in on. It is kept with the request; the link uses the primary domain.
func (s *Service) RequestPasswordReset(ctx context.Context, email, host string, m Meta) error {
	email, err := ParseStaffEmail(email)
	if err != nil {
		return err
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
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
			{"staff_reset_email", email, s.cfg.StaffFailPerEmail},
			{"staff_reset_ip", m.IP, s.cfg.StaffFailPerIP},
		}
		for _, c := range checks {
			wait, limited, err := s.limited(ctx, tx, tenantID, now, c.bucket, c.key, c.max)
			if err != nil {
				return err
			}
			if limited {
				result = &RateLimitedError{RetryAfter: wait}
				return s.audit(ctx, tx, now, tenantID, SubjectStaff, nil, "staff_password_reset_blocked", nil, m.IP,
					map[string]any{"reason": "rate_limited"})
			}
		}
		for _, c := range checks {
			if err := s.addEvent(ctx, tx, tenantID, now, c.bucket, c.key); err != nil {
				return err
			}
		}
		q := authdb.New(tx)
		if err := q.TrimPasswordResets(ctx, authdb.TrimPasswordResetsParams{TenantID: tenantID, Before: now.Add(-passwordResetKeep)}); err != nil {
			return fmt.Errorf("auth: trim resets: %w", err)
		}
		id, err := q.InsertPasswordReset(ctx, authdb.InsertPasswordResetParams{
			TenantID: tenantID, Email: email, Host: host, ExpiresAt: now.Add(passwordResetTTL), CreatedAt: now})
		if err != nil {
			return fmt.Errorf("auth: record reset: %w", err)
		}
		if ref, err = events.Save(ctx, tx, tenantID, TypePasswordReset, passwordResetPayload{RequestID: id}); err != nil {
			return err
		}
		return s.audit(ctx, tx, now, tenantID, SubjectStaff, nil, "staff_password_reset_requested", nil, m.IP,
			map[string]any{"email": email})
	})
	if err != nil {
		return err
	}
	if result != nil {
		return result
	}
	s.otp.Publish(ctx, ref)
	return nil
}

// ResetPassword replaces the password of the account a reset token was made for. The token works once. Every session
// and half finished sign in of the account ends, and no session is opened: the next sign in asks for the second
// factor as always.
func (s *Service) ResetPassword(ctx context.Context, token, next string, m Meta) error {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	var result error
	err := s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.Now()
		wait, limited, err := s.limited(ctx, tx, tenantID, now, "staff_reset_fail_ip", m.IP, s.cfg.StaffFailPerIP)
		if err != nil {
			return err
		}
		if limited {
			result = &RateLimitedError{RetryAfter: wait}
			return s.audit(ctx, tx, now, tenantID, SubjectStaff, nil, "staff_password_reset_blocked", nil, m.IP,
				map[string]any{"reason": "rate_limited"})
		}
		fail := func() error {
			result = ErrInvalidReset
			if err := s.addEvent(ctx, tx, tenantID, now, "staff_reset_fail_ip", m.IP); err != nil {
				return err
			}
			return s.audit(ctx, tx, now, tenantID, SubjectStaff, nil, "staff_password_reset_failed", nil, m.IP, map[string]any{})
		}
		q := authdb.New(tx)
		r, err := q.GetPasswordResetByToken(ctx, authdb.GetPasswordResetByTokenParams{TenantID: tenantID, TokenHash: hashToken(token), Now: now})
		if errors.Is(err, pgx.ErrNoRows) {
			return fail()
		}
		if err != nil {
			return fmt.Errorf("auth: load reset: %w", err)
		}
		old, err := q.GetStaffPasswordForUpdate(ctx, authdb.GetStaffPasswordForUpdateParams{TenantID: tenantID, ID: r.StaffID})
		if errors.Is(err, pgx.ErrNoRows) {
			return fail()
		}
		if err != nil {
			return fmt.Errorf("auth: load staff: %w", err)
		}
		if !equalHash(hashToken(old), r.PasswordFingerprint) {
			return fail()
		}
		// Hashed only for a good link: it is slow on purpose, so a limited or refused call does not pay for it. A weak
		// password rolls the transaction back, so it does not spend the link.
		hash, err := HashPassword(next)
		if err != nil {
			return err
		}
		used, err := q.UsePasswordReset(ctx, authdb.UsePasswordResetParams{TenantID: tenantID, ID: r.ID, Now: now})
		if err != nil {
			return fmt.Errorf("auth: use reset: %w", err)
		}
		if used != 1 {
			return fail()
		}
		if err := q.SetStaffPassword(ctx, authdb.SetStaffPasswordParams{TenantID: tenantID, ID: r.StaffID, PasswordHash: hash}); err != nil {
			return fmt.Errorf("auth: set password: %w", err)
		}
		// Sign ins first, as in ChangeOwnPassword.
		if err := q.ConsumeStaffMFAChallenges(ctx, authdb.ConsumeStaffMFAChallengesParams{TenantID: tenantID, StaffID: r.StaffID, Now: now}); err != nil {
			return fmt.Errorf("auth: end sign ins: %w", err)
		}
		n, err := q.RevokeStaffSessions(ctx, authdb.RevokeStaffSessionsParams{TenantID: tenantID, StaffID: r.StaffID, Reason: "password_reset", Now: now})
		if err != nil {
			return fmt.Errorf("auth: revoke sessions: %w", err)
		}
		return s.audit(ctx, tx, now, tenantID, SubjectStaff, &r.StaffID, "staff_password_reset", nil, m.IP, map[string]any{"sessions": n})
	})
	if err != nil {
		return err
	}
	return result
}

// PasswordResetMailer handles TypePasswordReset in the worker. Providers are tried in order while one answers
// notify.ErrProviderUnavailable. A provider that writes messages to the log must not be among them in production:
// the message holds the reset link.
type PasswordResetMailer struct {
	DB        *db.Pool
	Providers []notify.Provider
	Log       *slog.Logger
	Now       func() time.Time
}

// Register adds the handler to the consumer.
func (h PasswordResetMailer) Register(c *events.Consumer) {
	c.Handle(TypePasswordReset, events.Handler{Run: h.Run, Policy: events.PolicyShort})
}

// Run makes the token, stores its hash and sends the link. A retry makes a new token, which replaces the one that
// never arrived. A request for an unknown or inactive account, or one already sent, does nothing.
func (h PasswordResetMailer) Run(ctx context.Context, ev events.Event) error {
	var p passwordResetPayload
	if err := json.Unmarshal(ev.Payload, &p); err != nil || !validUUID(p.RequestID) {
		return events.Permanent(errors.New("auth: bad password reset payload"))
	}
	now := time.Now
	if h.Now != nil {
		now = h.Now
	}
	token, tokenHash, err := newToken(resetPrefix)
	if err != nil {
		return err
	}
	var (
		id          int64
		email, host string
		found       bool
	)
	err = h.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := authdb.New(tx)
		r, err := q.GetUnsentPasswordReset(ctx, authdb.GetUnsentPasswordResetParams{TenantID: ev.TenantID, ResetUuid: p.RequestID, Now: now()})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("auth: load reset: %w", err)
		}
		staff, err := q.GetStaffForLogin(ctx, authdb.GetStaffForLoginParams{TenantID: ev.TenantID, Email: r.Email})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !staff.Active) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("auth: load staff: %w", err)
		}
		// The link goes to the shop's primary domain as it is now, not to the one the request came in on: that one may
		// have been replaced or removed since.
		if host, err = tenancy.PrimaryDomain(ctx, tx); err != nil {
			return err
		}
		id, email, found = r.ID, r.Email, true
		return q.SetPasswordResetToken(ctx, authdb.SetPasswordResetTokenParams{
			TenantID: ev.TenantID, ID: r.ID, StaffID: staff.ID, TokenHash: tokenHash, PasswordFingerprint: hashToken(staff.PasswordHash)})
	})
	if err != nil || !found {
		return err
	}
	// The token sits after the #, so it is never sent to a server or written to an access log.
	link := "https://" + host + "/admin/reset#token=" + token
	_, _, err = notify.SendWithFailover(ctx, h.Providers, notify.Message{
		ID: p.RequestID + "-" + strconv.FormatInt(now().Unix(), 10), Kind: "staff_password_reset", To: notify.Recipient{Email: email},
		Content: notify.Content{Subject: "Reset your staff password", Text: strings.Join([]string{
			"Someone asked to reset the password of this staff account at " + host + ".",
			"Open this link to choose a new password. It works once, for " + strconv.Itoa(int(passwordResetTTL.Minutes())) + " minutes:",
			link,
			"If you did not ask for this, ignore this message. Your password is unchanged.",
		}, "\n\n")},
	})
	if err != nil {
		if errors.Is(err, notify.ErrPermanent) {
			return events.Permanent(fmt.Errorf("auth: send reset link: %w", err))
		}
		return fmt.Errorf("auth: send reset link: %w", err)
	}
	return h.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return authdb.New(tx).MarkPasswordResetSent(ctx, authdb.MarkPasswordResetSentParams{TenantID: ev.TenantID, ID: id, Now: now()})
	})
}

func (s *Service) passwordResetRequest(c fiber.Ctx) error {
	var in struct {
		Email string `json:"email"`
	}
	if c.Bind().JSON(&in) != nil {
		return bad(c)
	}
	t, ok := tenancy.FromContext(c.Context())
	host := tenancy.NormalizeHost(c.Hostname())
	if !ok || t.ID == 0 || host == "" {
		return s.fail(c, db.ErrNoTenant)
	}
	switch err := s.RequestPasswordReset(c.Context(), in.Email, host, meta(c)); {
	case errors.Is(err, ErrInvalidEmail):
		return bad(c)
	case err != nil:
		return s.fail(c, err)
	}
	return c.SendStatus(fiber.StatusAccepted)
}

func (s *Service) passwordReset(c fiber.Ctx) error {
	var in struct {
		Token       string `json:"token"`
		NewPassword string `json:"new_password"`
	}
	if c.Bind().JSON(&in) != nil || in.Token == "" || in.NewPassword == "" {
		return bad(c)
	}
	switch err := s.ResetPassword(c.Context(), in.Token, in.NewPassword, meta(c)); {
	case err == nil:
		return c.SendStatus(fiber.StatusNoContent)
	case errors.Is(err, ErrInvalidReset):
		return httpx.Error(c, fiber.StatusBadRequest, "invalid_reset", "the link is wrong, used or expired")
	case errors.Is(err, ErrWeakPassword):
		return httpx.Error(c, fiber.StatusBadRequest, "weak_password",
			fmt.Sprintf("the new password needs at least %d characters", MinPasswordLength))
	default:
		return s.fail(c, err)
	}
}
