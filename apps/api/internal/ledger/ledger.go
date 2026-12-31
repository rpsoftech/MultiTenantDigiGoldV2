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
	TypeSIPBuy     = "sip_buy"
	TypeBuyOnline  = "buy_online"
	TypeWithdrawal = "withdrawal"
)

// Posting is one movement on one wallet. QuantityMg is signed: positive credits the wallet, negative debits it.
type Posting struct {
	CustomerID     int64
	StaffID        int64  // 0 when no staff member is involved
	Metal          string // "gold" or "silver"
	Type           string // TypeBuyCounter, TypeSIPBuy or TypeWithdrawal
	PaymentMode    string // "counter", "online", or empty
	QuoteID        int64  // 0 when no rate quote backs it
	QuantityMg     int64
	ValuePaise     int64 // value of the metal at RatePaiseG; the entry takes the sign of QuantityMg. Zero only for a withdrawal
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
	case p.CustomerID <= 0, p.QuantityMg == 0, p.ValuePaise < 0, p.PaidPaise < 0, p.DiscountPaise < 0, p.RatePaiseG < 0:
		return fmt.Errorf("%w: amounts", ErrBadPosting)
	// A withdrawal is a weight and carries no price. Everything else must have one.
	case p.Type != TypeWithdrawal && (p.ValuePaise == 0 || p.RatePaiseG == 0):
		return fmt.Errorf("%w: amounts", ErrBadPosting)
	case p.Metal != "gold" && p.Metal != "silver":
		return fmt.Errorf("%w: metal %q", ErrBadPosting, p.Metal)
	case p.Type != TypeBuyCounter && p.Type != TypeSIPBuy && p.Type != TypeBuyOnline && p.Type != TypeWithdrawal:
		return fmt.Errorf("%w: type %q", ErrBadPosting, p.Type)
	case (p.Type != TypeWithdrawal) != (p.QuantityMg > 0):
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
	// A key already used is answered before any wallet is created or locked, so a conflicting retry leaves no trace.
	if prev, found, err := findByKey(ctx, tx, tenantID, p); err != nil || found {
		return prev, err
	}
	walletID, err := WalletFor(ctx, tx, p.CustomerID, p.Metal)
	if err != nil {
		return Posted{}, err
	}
	// The wallet lock is held now, so a concurrent posting with the same key either finished before this point
	// (and is found here) or waits behind it.
	if prev, found, err := findByKey(ctx, tx, tenantID, p); err != nil || found {
		return prev, err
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

// findByKey returns the first posting made with the key, marked as a replay, when the new posting is the same one.
// A key reused for anything different is ErrKeyConflict.
func findByKey(ctx context.Context, tx pgx.Tx, tenantID int64, p Posting) (Posted, bool, error) {
	var (
		prev                                     Posted
		cus, qty, amt, rate, dis, value, quoteID int64
		metal, typ, mode                         string
	)
	err := tx.QueryRow(ctx, queries.Q("GetTransactionByKey"), tenantID, p.IdempotencyKey).
		Scan(&prev.TransactionID, &prev.TransactionUUID, &prev.WalletID, &cus, &metal, &typ, &mode, &quoteID, &qty, &amt,
			&rate, &dis, &value, &prev.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Posted{}, false, nil
	}
	if err != nil {
		return Posted{}, false, fmt.Errorf("ledger: find transaction: %w", err)
	}
	want := p.ValuePaise
	if p.QuantityMg < 0 {
		want = -want
	}
	if cus != p.CustomerID || metal != p.Metal || typ != p.Type || mode != p.PaymentMode || quoteID != p.QuoteID ||
		qty != p.QuantityMg || amt != p.PaidPaise || rate != p.RatePaiseG || dis != p.DiscountPaise || value != want {
		return Posted{}, false, ErrKeyConflict
	}
	prev.Replayed = true
	if prev.BalanceMg, err = Balance(ctx, tx, prev.WalletID); err != nil {
		return Posted{}, false, err
	}
	return prev, true, nil
}
