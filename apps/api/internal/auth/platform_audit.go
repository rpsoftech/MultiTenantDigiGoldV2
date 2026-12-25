package auth

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
)

// AuditPlatform appends the audit row of a platform user's change to something no tenant owns, in the caller's
// transaction. It opens the platform policies for that transaction, so call it from a platform route only. Never put
// secrets in detail.
func (s *Service) AuditPlatform(ctx context.Context, tx pgx.Tx, by PlatformAdmin, action, entity string, entityID int64, ip string,
	detail map[string]any) error {
	q := authdb.New(tx)
	if err := q.EnablePlatform(ctx); err != nil {
		return fmt.Errorf("auth: enable platform: %w", err)
	}
	return platformAudit(ctx, q, s.Now(), platformEvent{actorID: by.StaffID, action: action, entity: entity, entityID: entityID,
		ip: ip, detail: detail})
}
