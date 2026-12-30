package auth

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
)

// temporaryPasswordBytes is the randomness of a password made by a reset: 120 bits, 24 characters.
const temporaryPasswordBytes = 15

// ChangePlatformPassword replaces the caller's password. It needs the current one and an authenticator code entered
// again shortly before. The caller's session stays. Every other session of the account, every half finished sign in
// and every impersonation another session started ends. Wrong current passwords are limited per account and address.
func (s *Service) ChangePlatformPassword(ctx context.Context, a PlatformAdmin, current, next string, m Meta) error {
	if !s.Fresh(a) {
		return ErrReverifyRequired
	}
	var result error
	err := s.platformTx(ctx, func(ctx context.Context, tx pgx.Tx, q *authdb.Queries) error {
		now := s.Now()
		buckets := []struct {
			bucket, key string
			max         int
		}{
			{"platform_password_account", a.UUID, s.cfg.StaffFailPerEmail},
			{"platform_password_ip", m.IP, s.cfg.StaffFailPerIP},
		}
		for _, c := range buckets {
			wait, limited, err := s.platformLimited(ctx, q, now, c.bucket, c.key, c.max)
			if err != nil {
				return err
			}
			if limited {
				result = &RateLimitedError{RetryAfter: wait}
				return platformAudit(ctx, q, now, platformEvent{actorID: a.StaffID, action: "platform_password_change_blocked", ip: m.IP,
					detail: map[string]any{"reason": "rate_limited"}})
			}
		}
		old, err := q.GetPlatformPasswordForUpdate(ctx, a.StaffID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrUnauthorized
		}
		if err != nil {
			return fmt.Errorf("auth: load platform user: %w", err)
		}
		if !VerifyPassword(current, old) {
			result = ErrWrongPassword
			for _, c := range buckets {
				if err := s.platformEventAdd(ctx, q, now, c.bucket, c.key); err != nil {
					return err
				}
			}
			return platformAudit(ctx, q, now, platformEvent{actorID: a.StaffID, action: "platform_password_change_failed", ip: m.IP})
		}
		if next == current {
			result = ErrSamePassword
			return nil
		}
		// A weak password rolls the transaction back.
		hash, err := HashPassword(next)
		if err != nil {
			return err
		}
		if err := q.SetPlatformPassword(ctx, authdb.SetPlatformPasswordParams{ID: a.StaffID, PasswordHash: hash}); err != nil {
			return fmt.Errorf("auth: set password: %w", err)
		}
		if err := s.endPlatformAccess(ctx, q, a.StaffID, a.SessionID, "password_changed", m); err != nil {
			return err
		}
		return platformAudit(ctx, q, now, platformEvent{actorID: a.StaffID, action: "platform_password_changed", entity: "staff_user",
			entityID: a.StaffID, ip: m.IP})
	})
	if err != nil {
		return err
	}
	return result
}

// ResetPlatformPassword gives another platform account a temporary password, returned once and stored only hashed.
// The account has to replace it at the next sign in, and all its access ends now. It needs the god role and a fresh
// code, and never works on the caller's own account.
func (s *Service) ResetPlatformPassword(ctx context.Context, by PlatformAdmin, accountUUID string, m Meta) (string, error) {
	if by.Role != PlatformGod {
		return "", ErrForbidden
	}
	if !s.Fresh(by) {
		return "", ErrReverifyRequired
	}
	// A uuid is the same in either case.
	if strings.EqualFold(accountUUID, by.UUID) {
		return "", ErrSelf
	}
	if !validUUID(accountUUID) {
		return "", ErrNotFound
	}
	raw := make([]byte, temporaryPasswordBytes)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("auth: temporary password: %w", err)
	}
	temporary := strings.ToLower(b32.EncodeToString(raw))
	hash, err := HashPassword(temporary)
	if err != nil {
		return "", err
	}
	err = s.platformTx(ctx, func(ctx context.Context, tx pgx.Tx, q *authdb.Queries) error {
		now := s.Now()
		id, err := q.ResetPlatformPassword(ctx, authdb.ResetPlatformPasswordParams{AdminUuid: accountUUID, PasswordHash: hash})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("auth: reset password: %w", err)
		}
		if err := s.endPlatformAccess(ctx, q, id, 0, "password_reset", m); err != nil {
			return err
		}
		return platformAudit(ctx, q, now, platformEvent{actorID: by.StaffID, action: "platform_password_reset", entity: "staff_user",
			entityID: id, ip: m.IP})
	})
	if err != nil {
		return "", err
	}
	return temporary, nil
}

// endPlatformAccess ends what an old password opened: half finished sign ins, sessions and their impersonations.
// keepSession 0 keeps none.
func (s *Service) endPlatformAccess(ctx context.Context, q *authdb.Queries, staffID, keepSession int64, reason string, m Meta) error {
	now := s.Now()
	// Sign ins first: one that is finishing right now then shows up in the sessions revoked next.
	if err := q.ConsumePlatformMFAChallenges(ctx, authdb.ConsumePlatformMFAChallengesParams{StaffID: staffID, Now: now}); err != nil {
		return fmt.Errorf("auth: end sign ins: %w", err)
	}
	if _, err := q.RevokePlatformSessions(ctx, authdb.RevokePlatformSessionsParams{StaffID: staffID, KeepID: keepSession, Now: now, Reason: reason}); err != nil {
		return fmt.Errorf("auth: revoke: %w", err)
	}
	return s.endImpersonations(ctx, q, now, endFilter{staffID: staffID, keepSessionID: keepSession, reason: reason, ip: m.IP})
}
