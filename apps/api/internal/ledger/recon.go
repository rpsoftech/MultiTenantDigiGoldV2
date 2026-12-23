package ledger

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger/ledgerdb"
)

// OnlineCredit is one online purchase credit as the daily reconciliation reads it. It is read only.
type OnlineCredit struct {
	// Key is the idempotency key, online_purchase:<provider>:<payment id>.
	Key             string
	TransactionUUID string
	Metal           string
	AmountPaise     int64
	QuantityMg      int64
	// EntryCount is how many credit entries (positive, not reversing, not reversed) the transaction has. More than one
	// is a double credit.
	EntryCount int
	// Reversed is true when reversing entries took back every credit entry: the metal is no longer credited.
	Reversed bool
}

// Reader reads the ledger for reports. It writes nothing.
type Reader struct {
	DB *db.Pool
	// Now is the clock of the report routes. Nil means time.Now.
	Now func() time.Time
}

// OnlineCreditsOn lists the tenant's online purchase credits created in [from, to). The tenant comes from ctx.
func (r Reader) OnlineCreditsOn(ctx context.Context, from, to time.Time) ([]OnlineCredit, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	var out []OnlineCredit
	err := r.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := ledgerdb.New(tx).ListOnlineCredits(ctx, ledgerdb.ListOnlineCreditsParams{TenantID: tenantID, FromTime: from, ToTime: to})
		for _, x := range rows {
			out = append(out, OnlineCredit{Key: x.Key, TransactionUUID: x.TransactionUuid, Metal: x.Metal, AmountPaise: x.AmountPaise,
				QuantityMg: x.QuantityMg, EntryCount: int(x.EntryCount), Reversed: x.HasReversal && x.EntryCount == 0})
		}
		return err
	})
	return out, err
}

// OnlineCreditsByKeys lists the tenant's online purchase credits under the given idempotency keys.
func (r Reader) OnlineCreditsByKeys(ctx context.Context, keys []string) ([]OnlineCredit, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	if len(keys) == 0 {
		return nil, nil
	}
	var out []OnlineCredit
	err := r.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := ledgerdb.New(tx).ListOnlineCreditsByKeys(ctx, ledgerdb.ListOnlineCreditsByKeysParams{TenantID: tenantID, Keys: keys})
		for _, x := range rows {
			out = append(out, OnlineCredit{Key: x.Key, TransactionUUID: x.TransactionUuid, Metal: x.Metal, AmountPaise: x.AmountPaise,
				QuantityMg: x.QuantityMg, EntryCount: int(x.EntryCount), Reversed: x.HasReversal && x.EntryCount == 0})
		}
		return err
	})
	return out, err
}

// OnlineCreditsReversedIn lists the tenant's online purchase credits, of any day, that got a reversing entry in
// [from, to). The tenant comes from ctx.
func (r Reader) OnlineCreditsReversedIn(ctx context.Context, from, to time.Time) ([]OnlineCredit, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	var out []OnlineCredit
	err := r.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := ledgerdb.New(tx).ListOnlineCreditsReversedIn(ctx, ledgerdb.ListOnlineCreditsReversedInParams{TenantID: tenantID, FromTime: from, ToTime: to})
		for _, x := range rows {
			out = append(out, OnlineCredit{Key: x.Key, TransactionUUID: x.TransactionUuid, Metal: x.Metal, AmountPaise: x.AmountPaise,
				QuantityMg: x.QuantityMg, EntryCount: int(x.EntryCount), Reversed: x.HasReversal && x.EntryCount == 0})
		}
		return err
	})
	return out, err
}

// Sale is one completed metal sale as the daily reconciliation reads it.
type Sale struct {
	TransactionUUID string
	// QuoteID is the internal id of the locked quote. It never leaves the server.
	QuoteID    int64
	Metal      string
	QuantityMg int64
	// ReversedMg is how much of it reversing entries have taken back, counted up to the end of the window asked for.
	ReversedMg int64
}

// SalesOn lists the tenant's completed sales with a quote created in [from, to). The tenant comes from ctx.
func (r Reader) SalesOn(ctx context.Context, from, to time.Time) ([]Sale, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	var out []Sale
	err := r.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := ledgerdb.New(tx).ListSales(ctx, ledgerdb.ListSalesParams{TenantID: tenantID, FromTime: from, ToTime: to})
		for _, x := range rows {
			out = append(out, Sale{TransactionUUID: x.TransactionUuid, QuoteID: x.QuoteID, Metal: x.Metal, QuantityMg: x.QuantityMg, ReversedMg: x.ReversedMg})
		}
		return err
	})
	return out, err
}

// SalesReversedIn lists the tenant's sales with a quote created before from that got a reversing entry in [from, to).
// The tenant comes from ctx.
func (r Reader) SalesReversedIn(ctx context.Context, from, to time.Time) ([]Sale, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	var out []Sale
	err := r.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := ledgerdb.New(tx).ListSalesReversedIn(ctx, ledgerdb.ListSalesReversedInParams{TenantID: tenantID, FromTime: from, ToTime: to})
		for _, x := range rows {
			out = append(out, Sale{TransactionUUID: x.TransactionUuid, QuoteID: x.QuoteID, Metal: x.Metal, QuantityMg: x.QuantityMg, ReversedMg: x.ReversedMg})
		}
		return err
	})
	return out, err
}
