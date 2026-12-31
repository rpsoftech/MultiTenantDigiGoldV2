package vendorbuy

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/vendorbuy/vendorbuydb"
)

// SaleKey is the idempotency key under which a sale is bought from the vendor.
func SaleKey(transactionUUID string) string { return "sale:" + transactionUUID }

// Order is one queued vendor order as the daily reconciliation reads it.
type Order struct {
	TransactionUUID string
	Metal           string
	QuantityMg      int64
	Status          string // pending, confirmed, failed
}

// Reader reads the vendor orders for reports. It writes nothing and never calls the vendor.
type Reader struct{ DB *db.Pool }

// OrdersOn lists the tenant's orders for sales created in [from, to). The tenant comes from ctx.
func (r Reader) OrdersOn(ctx context.Context, from, to time.Time) ([]Order, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	var out []Order
	err := r.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := vendorbuydb.New(tx).ListOrdersForRecon(ctx, vendorbuydb.ListOrdersForReconParams{TenantID: tenantID, FromTime: from, ToTime: to})
		for _, x := range rows {
			out = append(out, Order{TransactionUUID: x.TransactionUuid, Metal: x.Metal, QuantityMg: x.QuantityMg, Status: x.Status})
		}
		return err
	})
	return out, err
}

// OrdersFor lists the tenant's orders for the given sales. The tenant comes from ctx.
func (r Reader) OrdersFor(ctx context.Context, transactionUUIDs []string) ([]Order, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	if len(transactionUUIDs) == 0 {
		return nil, nil
	}
	var out []Order
	err := r.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := vendorbuydb.New(tx).ListOrdersForSales(ctx, vendorbuydb.ListOrdersForSalesParams{TenantID: tenantID, TransactionUuids: transactionUUIDs})
		for _, x := range rows {
			out = append(out, Order{TransactionUUID: x.TransactionUuid, Metal: x.Metal, QuantityMg: x.QuantityMg, Status: x.Status})
		}
		return err
	})
	return out, err
}
