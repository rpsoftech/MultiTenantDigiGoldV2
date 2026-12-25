package tenancy

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy/tenancydb"
)

// Store looks tenants up in the database.
type Store interface {
	ByDomain(ctx context.Context, domain string) (Tenant, error)
}

// UUIDStore finds a tenant by its public uuid, for a caller that has no domain: the mobile app.
type UUIDStore interface {
	ByUUID(ctx context.Context, uuid string) (Tenant, error)
}

// PGStore is the PostgreSQL store.
type PGStore struct{ Pool *db.Pool }

// ByDomain finds the tenant that owns domain. Row-level security hides every other row: only the single
// domain named by app.lookup_domain is visible, and only for this transaction.
func (s PGStore) ByDomain(ctx context.Context, domain string) (Tenant, error) {
	var t Tenant
	err := s.Pool.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := tenancydb.New(tx)
		if err := q.SetLookupDomain(ctx, domain); err != nil {
			return err
		}
		r, err := q.GetTenantByDomain(ctx, domain)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		t.ID, t.UUID, t.Name, t.Status, t.ExportUntil = r.ID, r.Uuid, r.Name, Status(r.Status), r.ExportUntil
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

// ByUUID finds the tenant with this public uuid, which must be in canonical form. Row-level security hides every
// other row: only the tenant named by app.lookup_uuid is visible, and only for this transaction.
func (s PGStore) ByUUID(ctx context.Context, uuid string) (Tenant, error) {
	var t Tenant
	err := s.Pool.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := tenancydb.New(tx)
		if err := q.SetLookupUUID(ctx, uuid); err != nil {
			return err
		}
		r, err := q.GetTenantByUUID(ctx, uuid)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		t.ID, t.UUID, t.Name, t.Status, t.ExportUntil = r.ID, r.Uuid, r.Name, Status(r.Status), r.ExportUntil
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Tenant{}, err
		}
		return Tenant{}, fmt.Errorf("tenancy: lookup tenant %s: %w", strconv.Quote(uuid), err)
	}
	return t, nil
}

// ByID reads the tenant of the context (db.WithTenantID): row-level security shows no other. It is for a caller that
// found the tenant another way (an API key) and still has to honour its status.
func (s PGStore) ByID(ctx context.Context, id int64) (Tenant, error) {
	var t Tenant
	err := s.Pool.WithTenantTx(db.WithTenantID(ctx, id), func(ctx context.Context, tx pgx.Tx) error {
		r, err := tenancydb.New(tx).GetTenantByID(ctx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		t.ID, t.UUID, t.Name, t.Status, t.ExportUntil = r.ID, r.Uuid, r.Name, Status(r.Status), r.ExportUntil
		return nil
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return Tenant{}, err
		}
		return Tenant{}, fmt.Errorf("tenancy: lookup tenant %d: %w", id, err)
	}
	return t, nil
}

// PlatformDefaultTenantID returns the id of the tenant flagged as the platform default, or 0 when none is flagged.
// It needs no tenant in the context: the platform_default_lookup policy shows that one row to every session.
func (s PGStore) PlatformDefaultTenantID(ctx context.Context) (int64, error) {
	var id int64
	err := s.Pool.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		got, err := tenancydb.New(tx).GetPlatformDefaultTenant(ctx)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		id = got
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("tenancy: platform default tenant: %w", err)
	}
	return id, nil
}
