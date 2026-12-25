package ledger

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Passbook page sizes.
const (
	DefaultPage = 50
	MaxPage     = 200
)

// Holdings is what a customer owns, in milligrams, summed from the ledger.
type Holdings struct {
	GoldMg   int64
	SilverMg int64
}

// Entry is one line of a customer's passbook. QuantityMg and AmountPaise are signed: positive came in, negative went
// out. AmountPaise is the value of the metal at the rate of the movement.
type Entry struct {
	UUID        string
	Kind        string // the transaction type, or "reversal"
	Metal       string
	QuantityMg  int64
	AmountPaise int64
	CreatedAt   time.Time
	// TransactionUUID names the purchase behind the entry, to ask for its invoice. Empty for anything else.
	TransactionUUID string
}

// Holdings reads the balances of one customer of the tenant in ctx.
func (r Reader) Holdings(ctx context.Context, customerID int64) (Holdings, error) {
	var h Holdings
	err := r.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if h.GoldMg, err = BalanceFor(ctx, tx, customerID, "gold"); err != nil {
			return err
		}
		h.SilverMg, err = BalanceFor(ctx, tx, customerID, "silver")
		return err
	})
	return h, err
}

// Passbook lists a customer's entries, newest first, starting after the entry with the uuid before (empty for the
// newest). more reports whether older entries remain. before must be empty or a uuid; an entry of another customer
// gives an empty page.
func (r Reader) Passbook(ctx context.Context, customerID int64, before string, limit int) (out []Entry, more bool, err error) {
	if limit <= 0 {
		limit = DefaultPage
	}
	limit = min(limit, MaxPage)
	err = r.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, queries.Q("CustomerEntries"), customerID, before, limit+1)
		if err != nil {
			return fmt.Errorf("ledger: passbook: %w", err)
		}
		out, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (Entry, error) {
			var e Entry
			err := row.Scan(&e.UUID, &e.Kind, &e.Metal, &e.QuantityMg, &e.AmountPaise, &e.CreatedAt, &e.TransactionUUID)
			return e, err
		})
		if err != nil {
			return fmt.Errorf("ledger: passbook: %w", err)
		}
		return nil
	})
	if len(out) > limit {
		out, more = out[:limit], true
	}
	return out, more, err
}
