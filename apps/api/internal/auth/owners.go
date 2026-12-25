package auth

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

// Owners finds who to tell at the shop of the transaction, for messages other modules send to the owner.
type Owners struct{}

// ActiveOwners lists the public uuids of the shop's active owners.
func (Owners) ActiveOwners(ctx context.Context, tx pgx.Tx) ([]string, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	ids, err := authdb.New(tx).ListActiveOwnerUUIDs(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("auth: list owners: %w", err)
	}
	return ids, nil
}

// ActiveOwnerEmail is the address of one active owner, empty when the account is not one any more.
func (Owners) ActiveOwnerEmail(ctx context.Context, tx pgx.Tx, staffUUID string) (string, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return "", db.ErrNoTenant
	}
	email, err := authdb.New(tx).GetActiveOwnerEmail(ctx, authdb.GetActiveOwnerEmailParams{TenantID: tenantID, Uuid: staffUUID})
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("auth: owner email: %w", err)
	}
	return email, nil
}
