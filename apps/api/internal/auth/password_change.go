package auth

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
)

var (
	// ErrWrongPassword means the current password given with a password change is not the account's.
	ErrWrongPassword = errors.New("auth: current password is wrong")
	// ErrSamePassword means the new password is the current one.
	ErrSamePassword = errors.New("auth: new password is the current one")
)

// ChangeOwnPassword replaces the caller's password after checking the current one. Every other session and half
// finished sign in of the account ends; the caller's own session stays. Wrong current passwords are limited per
// account and per address.
func (s *Service) ChangeOwnPassword(ctx context.Context, p Principal, current, next string, m Meta) error {
	// An impersonating platform admin has no password in the shop.
	if p.Type != SubjectStaff || p.Impersonation != nil {
		return ErrForbidden
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	account := strconv.FormatInt(p.StaffID, 10)
	var result error
	err := s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.Now()
		record := func(action string, detail map[string]any) error {
			return s.audit(ctx, tx, now, tenantID, SubjectStaff, &p.StaffID, action, nil, m.IP, detail)
		}
		for _, c := range []struct {
			bucket, key string
			max         int
		}{
			{"staff_password_account", account, s.cfg.StaffFailPerEmail},
			{"staff_password_ip", m.IP, s.cfg.StaffFailPerIP},
		} {
			wait, limited, err := s.limited(ctx, tx, tenantID, now, c.bucket, c.key, c.max)
			if err != nil {
				return err
			}
			if limited {
				result = &RateLimitedError{RetryAfter: wait}
				return record("staff_password_change_blocked", map[string]any{"reason": "rate_limited"})
			}
		}

		q := authdb.New(tx)
		old, err := q.GetStaffPasswordForUpdate(ctx, authdb.GetStaffPasswordForUpdateParams{TenantID: tenantID, ID: p.StaffID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnauthorized
		}
		if err != nil {
			return fmt.Errorf("auth: load staff: %w", err)
		}
		if !VerifyPassword(current, old) {
			result = ErrWrongPassword
			if err := s.addEvent(ctx, tx, tenantID, now, "staff_password_account", account); err != nil {
				return err
			}
			if err := s.addEvent(ctx, tx, tenantID, now, "staff_password_ip", m.IP); err != nil {
				return err
			}
			return record("staff_password_change_failed", map[string]any{})
		}
		if next == current {
			result = ErrSamePassword
			return nil
		}

		// Hashed only now: it is slow on purpose, so a limited or refused call does not pay for it. A weak password
		// rolls the transaction back.
		hash, err := HashPassword(next)
		if err != nil {
			return err
		}
		if err := q.SetStaffPassword(ctx, authdb.SetStaffPasswordParams{TenantID: tenantID, ID: p.StaffID, PasswordHash: hash}); err != nil {
			return fmt.Errorf("auth: set password: %w", err)
		}
		// Sign ins first: one that is finishing right now then shows up in the sessions revoked next.
		if err := q.ConsumeStaffMFAChallenges(ctx, authdb.ConsumeStaffMFAChallengesParams{TenantID: tenantID, StaffID: p.StaffID, Now: now}); err != nil {
			return fmt.Errorf("auth: end sign ins: %w", err)
		}
		n, err := q.RevokeOtherStaffSessions(ctx, authdb.RevokeOtherStaffSessionsParams{
			TenantID: tenantID, StaffID: p.StaffID, KeepSessionUuid: p.SessionUUID, Now: now})
		if err != nil {
			return fmt.Errorf("auth: revoke sessions: %w", err)
		}
		return record("staff_password_changed", map[string]any{"sessions": n})
	})
	if err != nil {
		return err
	}
	return result
}

func (s *Service) changePassword(c fiber.Ctx) error {
	var in struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if c.Bind().JSON(&in) != nil || in.CurrentPassword == "" || in.NewPassword == "" {
		return bad(c)
	}
	p, _ := PrincipalFrom(c.Context())
	// Not 401 for a wrong current password: the session is fine, and clients treat 401 as signed out.
	switch err := s.ChangeOwnPassword(c.Context(), p, in.CurrentPassword, in.NewPassword, meta(c)); {
	case err == nil:
		return c.SendStatus(fiber.StatusNoContent)
	case errors.Is(err, ErrWrongPassword):
		return httpx.Error(c, fiber.StatusBadRequest, "wrong_password", "the current password is wrong")
	case errors.Is(err, ErrWeakPassword):
		return httpx.Error(c, fiber.StatusBadRequest, "weak_password",
			fmt.Sprintf("the new password needs at least %d characters", MinPasswordLength))
	case errors.Is(err, ErrSamePassword):
		return httpx.Error(c, fiber.StatusBadRequest, "same_password", "the new password is the current one")
	default:
		return s.fail(c, err)
	}
}
