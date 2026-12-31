package tenancy

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy/tenancydb"
)

// Billing models (tenants.billing_model).
const (
	BillingSubscription   = "subscription"
	BillingPerTransaction = "per_transaction"
)

// Record is a tenant as the platform sees it. The internal id stays on the server.
type Record struct {
	ID              int64
	UUID            string
	Name            string
	Status          Status
	BillingModel    string
	ExportUntil     *time.Time
	PlatformDefault bool
	CreatedAt       time.Time
	Domains         []string // the primary one first
}

// Get returns the tenant with that public uuid, or nothing. Only platform code may call it.
func (s PGStore) Get(ctx context.Context, tenantUUID string) ([]Record, error) {
	return s.list(ctx, tenancydb.ListAllTenantsParams{TenantUuid: tenantUUID, MaxRows: 1})
}

// Page returns up to limit tenants created after the one with uuid after, or the first ones. Only platform code may call it.
func (s PGStore) Page(ctx context.Context, after string, limit int) ([]Record, error) {
	return s.list(ctx, tenancydb.ListAllTenantsParams{AfterUuid: after, MaxRows: int32(limit)})
}

func (s PGStore) list(ctx context.Context, p tenancydb.ListAllTenantsParams) ([]Record, error) {
	out := []Record{}
	err := s.Pool.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := tenancydb.New(tx)
		if err := q.EnablePlatform(ctx); err != nil {
			return err
		}
		rows, err := q.ListAllTenants(ctx, p)
		if err != nil {
			return err
		}
		for _, r := range rows {
			out = append(out, Record{ID: r.ID, UUID: r.Uuid, Name: r.Name, Status: Status(r.Status), BillingModel: r.BillingModel,
				ExportUntil: r.ExportUntil, PlatformDefault: r.IsPlatformDefault, CreatedAt: r.CreatedAt, Domains: r.Domains})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("tenancy: list tenants: %w", err)
	}
	return out, nil
}

// The changes below run in tx, which must be scoped to the tenant (db.WithTenantID), so the caller can audit them in
// the same transaction.

// SetStatus moves the tenant of tx to status. exportUntil is kept only for a lapsed tenant.
func SetStatus(ctx context.Context, tx pgx.Tx, status Status, exportUntil *time.Time) error {
	id, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	n, err := tenancydb.New(tx).SetTenantStatus(ctx, tenancydb.SetTenantStatusParams{ID: id, Status: string(status), ExportUntil: exportUntil})
	return changed(n, err)
}

// SetBilling sets the plan of the tenant of tx.
func SetBilling(ctx context.Context, tx pgx.Tx, model string) error {
	id, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	n, err := tenancydb.New(tx).SetTenantBilling(ctx, tenancydb.SetTenantBillingParams{ID: id, BillingModel: model})
	return changed(n, err)
}

// SetPlatformDefault makes the tenant of tx the platform default, or stops it being one. There is one at most, so
// making it takes the flag from whoever had it.
func SetPlatformDefault(ctx context.Context, tx pgx.Tx, isDefault bool) error {
	id, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	q := tenancydb.New(tx)
	if isDefault {
		if err := q.EnablePlatform(ctx); err != nil {
			return fmt.Errorf("tenancy: enable platform: %w", err)
		}
		if err := q.ClearPlatformDefault(ctx, id); err != nil {
			return fmt.Errorf("tenancy: clear platform default: %w", err)
		}
	}
	n, err := q.SetPlatformDefault(ctx, tenancydb.SetPlatformDefaultParams{ID: id, IsDefault: isDefault})
	return changed(n, err)
}

func changed(n int64, err error) error {
	if err != nil {
		return fmt.Errorf("tenancy: update tenant: %w", err)
	}
	if n != 1 {
		return ErrNotFound
	}
	return nil
}
