package ledger

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

// Errors of Reverse.
var (
	ErrAlreadyReversed = errors.New("ledger: entry was already reversed")
	ErrEntryNotFound   = errors.New("ledger: entry not found")
	ErrNotReversible   = errors.New("ledger: a reversing entry cannot be reversed")
)

// reversesOnceIndex is the unique index that allows one reversal per entry (migration 0006).
const reversesOnceIndex = "ledger_entries_reverses_once"

// Reversal is the result of Reverse.
type Reversal struct {
	EntryUUID string // the new reversing entry
	WalletID  int64
	BalanceMg int64
}

// Reverse corrects an entry by appending its mirror image: same wallet, metal and transaction, opposite signs,
// reverses_entry_id pointing at the original. The original is never touched.
//
// An entry can be reversed at most once. A second attempt, sequential or concurrent, returns ErrAlreadyReversed
// and writes nothing. That makes Reverse idempotent by itself, so it needs no separate key. The wallet row is
// locked first, so concurrent reversals of one entry queue up; the unique index on reverses_entry_id is the
// guard that holds even if a caller skips this function.
//
// Reversing a credit that was already withdrawn would take the balance below zero: ErrInsufficientBalance.
func Reverse(ctx context.Context, tx pgx.Tx, entryUUID string, now time.Time) (Reversal, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Reversal{}, db.ErrNoTenant
	}
	if now.IsZero() {
		return Reversal{}, fmt.Errorf("%w: time", ErrBadPosting)
	}
	var (
		id, walletID, txnID, qty, amount int64
		uuid, metal                      string
		isReversal                       bool
	)
	err := tx.QueryRow(ctx, queries.Q("GetEntryForReversal"), entryUUID).
		Scan(&id, &uuid, &walletID, &txnID, &metal, &qty, &amount, &isReversal)
	if errors.Is(err, pgx.ErrNoRows) {
		return Reversal{}, ErrEntryNotFound
	}
	if err != nil {
		// A malformed uuid is the caller's mistake, not a database fault.
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == "22P02" {
			return Reversal{}, ErrEntryNotFound
		}
		return Reversal{}, fmt.Errorf("ledger: find entry: %w", err)
	}
	if isReversal {
		return Reversal{}, ErrNotReversible
	}
	if err := tx.QueryRow(ctx, queries.Q("LockWalletByID"), walletID).Scan(&walletID); err != nil {
		return Reversal{}, fmt.Errorf("ledger: lock wallet: %w", err)
	}
	// Under the wallet lock a concurrent reversal has either committed (found here) or waits behind this one.
	var prior string
	switch err := tx.QueryRow(ctx, queries.Q("FindReversalOf"), id).Scan(&prior); {
	case err == nil:
		return Reversal{}, ErrAlreadyReversed
	case !errors.Is(err, pgx.ErrNoRows):
		return Reversal{}, fmt.Errorf("ledger: find reversal: %w", err)
	}
	bal, err := Balance(ctx, tx, walletID)
	if err != nil {
		return Reversal{}, err
	}
	if bal-qty < 0 {
		return Reversal{}, ErrInsufficientBalance
	}
	var out Reversal
	err = tx.QueryRow(ctx, queries.Q("InsertReversalEntry"), tenantID, walletID, txnID, metal, -qty, -amount, id, now).
		Scan(&out.EntryUUID)
	if err != nil {
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.Code == "23505" && pe.ConstraintName == reversesOnceIndex {
			return Reversal{}, ErrAlreadyReversed
		}
		return Reversal{}, fmt.Errorf("ledger: insert reversal: %w", err)
	}
	out.WalletID, out.BalanceMg = walletID, bal-qty
	return out, nil
}
