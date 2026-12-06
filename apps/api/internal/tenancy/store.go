package tenancy

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

// Store looks tenants up in the database.
type Store interface {
	ByDomain(ctx context.Context, domain string) (Tenant, error)
}

// PGStore is the PostgreSQL store.
type PGStore struct{ Pool *db.Pool }

// ByDomain finds the tenant that owns domain. Row-level security hides every other row: only the single
// domain named by app.lookup_domain is visible, and only for this transaction.
func (s PGStore) ByDomain(ctx context.Context, domain string) (Tenant, error) {
	var t Tenant
	err := s.Pool.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT set_config('app.lookup_domain', $1, true)", domain); err != nil {
			return err
		}
		var export *time.Time
		var id int64
		var status string
		err := tx.QueryRow(ctx, `
			SELECT t.id, t.uuid::text, t.name, t.status::text, t.export_until::timestamptz
			FROM tenant_domains d JOIN tenants t ON t.id = d.tenant_id
			WHERE d.domain = $1`, domain).Scan(&id, &t.UUID, &t.Name, &status, &export)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		t.ID, t.Status, t.ExportUntil = id, Status(status), export
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Tenant{}, err
		}
		return Tenant{}, fmt.Errorf("tenancy: lookup %s: %w", strconv.Quote(domain), err)
	}
	return t, nil
}
