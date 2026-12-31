package pricing

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing/pricingdb"
)

// Reader reads quotes for reports. It writes nothing.
type Reader struct{ DB *db.Pool }

// DynamicQuotes says which of the tenant's quotes (internal ids) were priced dynamically. The tenant comes from ctx.
func (r Reader) DynamicQuotes(ctx context.Context, ids []int64) (map[int64]bool, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	out := map[int64]bool{}
	if len(ids) == 0 {
		return out, nil
	}
	err := r.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := pricingdb.New(tx).ListDynamicQuoteIDs(ctx, pricingdb.ListDynamicQuoteIDsParams{TenantID: tenantID, Ids: ids})
		for _, id := range rows {
			out[id] = true
		}
		return err
	})
	return out, err
}
