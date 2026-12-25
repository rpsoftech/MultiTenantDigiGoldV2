package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

// Impersonation: a god mode platform user acts as the owner of one tenant. The token works on that tenant's routes
// only, lives a short while, cannot be refreshed and stops working when the platform session or the account does.
// Its start, every request made with it and its end are audit rows of the tenant that name the platform user, and
// every other audit row written during such a request is stamped with them too (db.WithOperator).

const impersonationPrefix = "dgi_"

const maxReason = 500

// ErrReason means an impersonation was asked for without saying why.
var ErrReason = errors.New("auth: a reason of 1 to 500 characters is required")

// Impersonation is set on a Principal that is a platform user acting for a tenant.
type Impersonation struct {
	UUID      string
	AdminID   int64
	AdminUUID string
	ExpiresAt time.Time
}

// ImpersonationGrant is what starting an impersonation returns.
type ImpersonationGrant struct {
	UUID            string    `json:"uuid"`
	TokenType       string    `json:"token_type"`
	AccessToken     string    `json:"access_token"`
	AccessExpiresAt time.Time `json:"access_expires_at"`
}

type endFilter struct {
	staffID, sessionID int64
	// keepSessionID names a platform session whose impersonations stay.
	keepSessionID int64
	sessionUUID   string
	onlyExpired        bool
	reason, ip         string
}

// endImpersonations ends the open sessions that match and writes one audit row for each, exactly once.
func (s *Service) endImpersonations(ctx context.Context, q *authdb.Queries, now time.Time, f endFilter) error {
	rows, err := q.EndImpersonations(ctx, authdb.EndImpersonationsParams{Now: now, Reason: f.reason, StaffID: f.staffID,
		PlatformSessionID: f.sessionID, KeepSessionID: f.keepSessionID, SessionUuid: f.sessionUUID, OnlyExpired: f.onlyExpired})
	if err != nil {
		return fmt.Errorf("auth: end impersonation: %w", err)
	}
	for _, r := range rows {
		if err := platformAudit(ctx, q, now, platformEvent{tenantID: r.TenantID, actorType: db.OperatorImpersonation,
			actorID: r.StaffID, impersonated: r.TenantID, action: "impersonation_end", entity: "impersonation_session", entityID: r.ID,
			ip: f.ip, detail: map[string]any{"session": r.Uuid, "reason": r.EndReason}}); err != nil {
			return err
		}
	}
	return nil
}

// StartImpersonation opens a god mode session on the tenant of ctx. It needs the god role and a fresh re-verification.
func (s *Service) StartImpersonation(ctx context.Context, a PlatformAdmin, reason string, m Meta) (ImpersonationGrant, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return ImpersonationGrant{}, db.ErrNoTenant
	}
	if a.Role != PlatformGod {
		return ImpersonationGrant{}, ErrForbidden
	}
	if !s.Fresh(a) {
		return ImpersonationGrant{}, ErrReverifyRequired
	}
	reason = strings.TrimSpace(reason)
	if reason == "" || !utf8.ValidString(reason) || utf8.RuneCountInString(reason) > maxReason {
		return ImpersonationGrant{}, ErrReason
	}
	token, hash, err := newToken(impersonationPrefix)
	if err != nil {
		return ImpersonationGrant{}, err
	}
	out := ImpersonationGrant{TokenType: "Bearer", AccessToken: token}
	err = s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := authdb.New(tx)
		if err := q.EnablePlatform(ctx); err != nil {
			return fmt.Errorf("auth: enable platform: %w", err)
		}
		now := s.Now()
		out.AccessExpiresAt = now.Add(s.cfg.ImpersonationTTL)
		r, err := q.InsertImpersonation(ctx, authdb.InsertImpersonationParams{TenantID: tenantID, StaffID: a.StaffID,
			PlatformSessionID: a.SessionID, Reason: reason, AccessHash: hash, Now: now, ExpiresAt: out.AccessExpiresAt})
		if err != nil {
			return fmt.Errorf("auth: start impersonation: %w", err)
		}
		out.UUID = r.Uuid
		return platformAudit(ctx, q, now, platformEvent{tenantID: tenantID, actorType: db.OperatorImpersonation, actorID: a.StaffID,
			impersonated: tenantID, action: "impersonation_start", entity: "impersonation_session", entityID: r.ID, ip: m.IP,
			detail: map[string]any{"session": r.Uuid, "reason": reason, "expires_at": out.AccessExpiresAt.UTC()}})
	})
	if err != nil {
		return ImpersonationGrant{}, err
	}
	return out, nil
}

// EndImpersonation ends one of the caller's own impersonations. Ending it again changes nothing; one that is not the
// caller's is ErrNotFound.
func (s *Service) EndImpersonation(ctx context.Context, a PlatformAdmin, sessionUUID string, m Meta) error {
	if !validUUID(sessionUUID) {
		return ErrNotFound
	}
	return s.platformTx(ctx, func(ctx context.Context, tx pgx.Tx, q *authdb.Queries) error {
		own, err := q.OwnsImpersonation(ctx, authdb.OwnsImpersonationParams{SessionUuid: sessionUUID, StaffID: a.StaffID})
		if err != nil {
			return fmt.Errorf("auth: find impersonation: %w", err)
		}
		if !own {
			return ErrNotFound
		}
		return s.endImpersonations(ctx, q, s.Now(), endFilter{staffID: a.StaffID, sessionUUID: sessionUUID, reason: "ended", ip: m.IP})
	})
}

// authenticateImpersonation resolves an impersonation token inside the tenant of ctx.
func (s *Service) authenticateImpersonation(ctx context.Context, tenantID int64, token string) (Principal, error) {
	var (
		p      Principal
		result error
	)
	err := s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := authdb.New(tx)
		if err := q.EnablePlatform(ctx); err != nil {
			return fmt.Errorf("auth: enable platform: %w", err)
		}
		now := s.Now()
		r, err := q.GetImpersonationByHash(ctx, authdb.GetImpersonationByHashParams{TenantID: tenantID, AccessHash: hashToken(token)})
		if errors.Is(err, pgx.ErrNoRows) {
			result = ErrUnauthorized
			return nil
		}
		if err != nil {
			return fmt.Errorf("auth: load impersonation: %w", err)
		}
		reason := ""
		switch {
		case r.EndedAt != nil:
			result = ErrUnauthorized
			return nil
		case !r.ExpiresAt.After(now):
			reason = "expired"
		case !r.Active || r.PlatformRole != PlatformGod:
			reason = "account_deactivated"
		case r.SessionRevokedAt != nil:
			reason = "platform_logout"
		}
		if reason != "" {
			result = ErrUnauthorized
			return s.endImpersonations(ctx, q, now, endFilter{sessionUUID: r.Uuid, reason: reason})
		}
		p = Principal{SessionUUID: r.Uuid, Type: SubjectStaff, SubjectUUID: r.StaffUuid, Role: RoleOwner, StaffID: r.StaffID,
			Impersonation: &Impersonation{UUID: r.Uuid, AdminID: r.StaffID, AdminUUID: r.StaffUuid, ExpiresAt: r.ExpiresAt}}
		return nil
	})
	if err != nil {
		return Principal{}, err
	}
	return p, result
}

// recordImpersonatedRequest writes the audit row of one request made with an impersonation token, before it runs:
// a request that cannot be recorded is not served. The query string is left out.
func (s *Service) recordImpersonatedRequest(ctx context.Context, p Principal, method, path string, m Meta) error {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	return s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return s.audit(ctx, tx, s.Now(), tenantID, db.OperatorImpersonation, &p.StaffID, "impersonation_request", nil, m.IP,
			map[string]any{"session": p.Impersonation.UUID, "method": method, "path": path})
	})
}
