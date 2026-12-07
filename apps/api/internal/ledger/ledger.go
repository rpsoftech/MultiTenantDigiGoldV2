// Package ledger posts money and metal movements. It is the only writer of ledger_entries for counter credits
// and withdrawals.
//
// Rules it enforces:
//   - ledger_entries is append-only. A correction is a new reversing entry, never an update.
//   - A wallet balance is the sum of its entries. Nothing else stores a balance.
//   - A posting runs under a row lock on the wallet, so two postings to one wallet are serial and a debit can
//     never take the balance below zero, however many run at once.
//   - Every posting carries an idempotency key. Posting the same key again returns the first result and writes nothing.
//   - Metal is integer milligrams and money is integer paise.
package ledger

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sqlq"
)

//go:embed queries/*.sql
var queryFS embed.FS

var queries = sqlq.Load(queryFS, "queries")

// Errors a caller maps to client answers.
var (
	ErrInsufficientBalance = errors.New("ledger: insufficient balance")
	ErrKeyConflict         = errors.New("ledger: idempotency key was used for a different posting")
	ErrBadPosting          = errors.New("ledger: invalid posting")
)

// Transaction types, matching txn_type_t.
const (
	TypeBuyCounter = "buy_counter"
	TypeWithdrawal = "withdrawal"
)

// Posting is one movement on one wallet. QuantityMg is signed: positive credits the wallet, negative debits it.
type Posting struct {
	CustomerID     int64
	StaffID        int64  // 0 when no staff member is involved
	Metal          string // "gold" or "silver"
	Type           string // TypeBuyCounter or TypeWithdrawal
	PaymentMode    string // "counter", or empty
	QuoteID        int64  // 0 when no rate quote backs it
	QuantityMg     int64
	ValuePaise     int64 // value of the metal at RatePaiseG, always positive; the entry takes the sign of QuantityMg
	PaidPaise      int64 // what the customer paid, or was paid
	DiscountPaise  int64
	RatePaiseG     int64
	IP             string
	IdempotencyKey string
	Note           string
	Now            time.Time
}

// Posted is the result of a posting.
type Posted struct {
	TransactionID   int64
	TransactionUUID string
	EntryUUID       string // empty on a replay
	WalletID        int64
	BalanceMg       int64
	CreatedAt       time.Time
	Replayed        bool
}

func (p Posting) validate() error {
	switch {
	case p.CustomerID <= 0, p.QuantityMg == 0, p.ValuePaise <= 0, p.PaidPaise < 0, p.DiscountPaise < 0, p.RatePaiseG <= 0:
		return fmt.Errorf("%w: amounts", ErrBadPosting)
	case p.Metal != "gold" && p.Metal != "silver":
		return fmt.Errorf("%w: metal %q", ErrBadPosting, p.Metal)
	case p.Type != TypeBuyCounter && p.Type != TypeWithdrawal:
		return fmt.Errorf("%w: type %q", ErrBadPosting, p.Type)
	case (p.Type == TypeBuyCounter) != (p.QuantityMg > 0):
		return fmt.Errorf("%w: type and sign disagree", ErrBadPosting)
	case p.IdempotencyKey == "" || len(p.IdempotencyKey) > 200:
		return fmt.Errorf("%w: idempotency key", ErrBadPosting)
	case p.IP == "" || p.Now.IsZero():
		return fmt.Errorf("%w: ip and time", ErrBadPosting)
	}
	return nil
}

// WalletFor returns the wallet of the customer for the metal, creating it on first use, and locks the row until
// the transaction ends. Every balance decision must happen after this call.
func WalletFor(ctx context.Context, tx pgx.Tx, customerID int64, metal string) (int64, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return 0, db.ErrNoTenant
	}
	if _, err := tx.Exec(ctx, queries.Q("EnsureWallet"), tenantID, customerID, metal); err != nil {
		return 0, fmt.Errorf("ledger: ensure wallet: %w", err)
	}
	var id int64
	if err := tx.QueryRow(ctx, queries.Q("LockWallet"), customerID, metal).Scan(&id); err != nil {
		return 0, fmt.Errorf("ledger: lock wallet: %w", err)
	}
	return id, nil
}

// BalanceFor reads a customer's balance for a metal without locking anything. Use it to report a balance; use
// WalletFor before deciding anything from it.
func BalanceFor(ctx context.Context, tx pgx.Tx, customerID int64, metal string) (int64, error) {
	var n int64
	err := tx.QueryRow(ctx, queries.Q("BalanceFor"), customerID, metal).Scan(&n)
	if err != nil {
		return 0, fmt.Errorf("ledger: balance: %w", err)
	}
	return n, nil
}

// Balance is the sum of the wallet's entries in milligrams.
func Balance(ctx context.Context, tx pgx.Tx, walletID int64) (int64, error) {
	var n int64
	if err := tx.QueryRow(ctx, queries.Q("WalletBalance"), walletID).Scan(&n); err != nil {
		return 0, fmt.Errorf("ledger: balance: %w", err)
	}
	return n, nil
}

// Post writes the transaction and its ledger entry in tx, which must be a tenant transaction.
func Post(ctx context.Context, tx pgx.Tx, p Posting) (Posted, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Posted{}, db.ErrNoTenant
	}
	if err := p.validate(); err != nil {
		return Posted{}, err
	}
	walletID, err := WalletFor(ctx, tx, p.CustomerID, p.Metal)
	if err != nil {
		return Posted{}, err
	}

	// The wallet lock is held, so a concurrent posting with the same key either finished before this point
	// (and is found here) or waits behind it.
	var (
		prev     Posted
		prevCus  int64
		prevQty  int64
		prevTyp  string
		prevAmt  int64
		prevRate int64
		prevDis  int64
	)
	err = tx.QueryRow(ctx, queries.Q("GetTransactionByKey"), tenantID, p.IdempotencyKey).
		Scan(&prev.TransactionID, &prev.TransactionUUID, &prev.WalletID, &prevCus, &prevTyp, &prevQty, &prevAmt, &prevRate, &prevDis, &prev.CreatedAt)
	switch {
	case err == nil:
		if prevCus != p.CustomerID || prev.WalletID != walletID || prevQty != p.QuantityMg || prevTyp != p.Type ||
			prevAmt != p.PaidPaise || prevRate != p.RatePaiseG || prevDis != p.DiscountPaise {
			return Posted{}, ErrKeyConflict
		}
		prev.Replayed = true
		if prev.BalanceMg, err = Balance(ctx, tx, prev.WalletID); err != nil {
			return Posted{}, err
		}
		return prev, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return Posted{}, fmt.Errorf("ledger: find transaction: %w", err)
	}

	bal, err := Balance(ctx, tx, walletID)
	if err != nil {
		return Posted{}, err
	}
	if p.QuantityMg < 0 && bal+p.QuantityMg < 0 {
		return Posted{}, ErrInsufficientBalance
	}

	var staff, quote *int64
	if p.StaffID > 0 {
		staff = &p.StaffID
	}
	if p.QuoteID > 0 {
		quote = &p.QuoteID
	}
	out := Posted{WalletID: walletID, CreatedAt: p.Now, BalanceMg: bal + p.QuantityMg}
	if err := tx.QueryRow(ctx, queries.Q("InsertTransaction"),
		tenantID, p.CustomerID, walletID, p.Type, p.PaymentMode, quote, p.PaidPaise, p.QuantityMg, p.RatePaiseG,
		p.DiscountPaise, p.IP, p.IdempotencyKey, p.Note, staff, p.Now).Scan(&out.TransactionID, &out.TransactionUUID); err != nil {
		return Posted{}, fmt.Errorf("ledger: insert transaction: %w", err)
	}
	value := p.ValuePaise
	if p.QuantityMg < 0 {
		value = -value
	}
	if err := tx.QueryRow(ctx, queries.Q("InsertLedgerEntry"),
		tenantID, walletID, out.TransactionID, p.Metal, p.QuantityMg, value, p.Now).Scan(&out.EntryUUID); err != nil {
		return Posted{}, fmt.Errorf("ledger: insert entry: %w", err)
	}
	return out, nil
}
