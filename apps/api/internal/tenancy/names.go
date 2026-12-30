package tenancy

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy/tenancydb"
)

// Name is a tenant by its public uuid and name.
type Name struct {
	UUID string
	Name string
}

// Names returns the tenants of the internal ids. Only platform code may call it.
func (s PGStore) Names(ctx context.Context, ids []int64) (map[int64]Name, error) {
	out := map[int64]Name{}
	if len(ids) == 0 {
		return out, nil
	}
	err := s.Pool.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := tenancydb.New(tx)
		if err := q.EnablePlatform(ctx); err != nil {
			return err
		}
		rows, err := q.ListTenantNames(ctx, ids)
		if err != nil {
			return err
		}
		for _, r := range rows {
			out[r.ID] = Name{UUID: r.Uuid, Name: r.Name}
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("tenancy: tenant names: %w", err)
	}
	return out, nil
}
