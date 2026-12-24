package ledger

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger/ledgerdb"
)

// reversalKeyIndex is the unique index on the idempotency key of a reversal (migration 0039).
const reversalKeyIndex = "ledger_entries_reversal_key"

// ReversedTransaction is the result of ReverseTransaction.
type ReversedTransaction struct {
	TransactionID   int64
	TransactionUUID string
	EntryUUID       string // the reversing entry
	Metal           string
	QuantityMg      int64 // of the reversing entry, so negative for a reversed credit
	BalanceMg       int64
	Replayed        bool
}

// ReverseTransaction reverses the credit a transaction posted, in tx, which must be a tenant transaction. The same
// key on the same transaction returns the first reversal and writes nothing; on another it is ErrKeyConflict.
//
// Only a sale can be reversed. A debit is ErrNotReversible: giving metal back would leave the withdrawal that took
// it marked as completed.
func ReverseTransaction(ctx context.Context, tx pgx.Tx, transactionUUID, key string, now time.Time) (ReversedTransaction, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return ReversedTransaction{}, db.ErrNoTenant
	}
	if key == "" {
		return ReversedTransaction{}, fmt.Errorf("%w: idempotency key", ErrBadPosting)
	}
	if _, err := uuid.Parse(transactionUUID); err != nil {
		return ReversedTransaction{}, ErrEntryNotFound
	}
	q := ledgerdb.New(tx)
	t, err := q.GetTransactionForReversal(ctx, ledgerdb.GetTransactionForReversalParams{TenantID: tenantID, TransactionUuid: transactionUUID})
	if errors.Is(err, pgx.ErrNoRows) {
		return ReversedTransaction{}, ErrEntryNotFound
	}
	if err != nil {
		return ReversedTransaction{}, fmt.Errorf("ledger: find transaction: %w", err)
	}
	// Under the wallet lock a concurrent request with the same key has committed or waits behind this one.
	if _, err := q.LockWalletByID(ctx, t.WalletID); err != nil {
		return ReversedTransaction{}, fmt.Errorf("ledger: lock wallet: %w", err)
	}
	out := ReversedTransaction{TransactionID: t.ID, TransactionUUID: t.Uuid}
	prev, err := q.GetReversalByKey(ctx, ledgerdb.GetReversalByKeyParams{TenantID: tenantID, ReversalKey: key})
	switch {
	case err == nil:
		if prev.TransactionID != t.ID {
			return ReversedTransaction{}, ErrKeyConflict
		}
		out.EntryUUID, out.Metal, out.QuantityMg, out.Replayed = prev.Uuid, prev.Metal, prev.QuantityMg, true
		out.BalanceMg, err = Balance(ctx, tx, t.WalletID)
		return out, err
	case !errors.Is(err, pgx.ErrNoRows):
		return ReversedTransaction{}, fmt.Errorf("ledger: find reversal by key: %w", err)
	}
	if t.TxnType != TypeBuyCounter && t.TxnType != TypeBuyOnline && t.TxnType != TypeSIPBuy {
		return ReversedTransaction{}, ErrNotReversible
	}
	r, err := reverse(ctx, tx, t.EntryUuid, &key, now)
	if err != nil {
		// Two wallets do not share a lock, so one key sent for both at once is caught by the index.
		var pe *pgconn.PgError
		if errors.As(err, &pe) && pe.ConstraintName == reversalKeyIndex {
			return ReversedTransaction{}, ErrKeyConflict
		}
		return ReversedTransaction{}, err
	}
	written, err := q.GetReversalByKey(ctx, ledgerdb.GetReversalByKeyParams{TenantID: tenantID, ReversalKey: key})
	if err != nil {
		return ReversedTransaction{}, fmt.Errorf("ledger: read reversal: %w", err)
	}
	out.EntryUUID, out.Metal, out.QuantityMg, out.BalanceMg = written.Uuid, written.Metal, written.QuantityMg, r.BalanceMg
	return out, nil
}
