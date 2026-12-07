package pricing

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

// Customer is the part of a customer the engine needs.
type Customer struct {
	ID   int64 // internal, never leaves the server
	UUID string
	KYC  KYCTier
}

// Store persists settings reads and quotes. The tenant comes from the context (db.WithTenantID).
type Store interface {
	Settings(ctx context.Context, m Metal) (Settings, error)
	AllSettings(ctx context.Context) ([]Settings, error)
	Customer(ctx context.Context, customerUUID string) (Customer, error)
	SaveQuote(ctx context.Context, customerID int64, q Quote) (string, error)
	Quote(ctx context.Context, customerID int64, quoteUUID string) (Quote, error)
}

// PGStore stores everything in Postgres under row-level security.
type PGStore struct{ Pool *db.Pool }

// Every statement lives in queries/ as a named .sql file, one per query.
//
//go:embed queries/*.sql
var queryFS embed.FS

func query(name string) string {
	b, err := queryFS.ReadFile("queries/" + name + ".sql")
	if err != nil {
		panic("pricing: missing query " + name)
	}
	return string(b)
}

var (
	sqlGetSettings  = query("get_pricing_settings")
	sqlListSettings = query("list_pricing_settings")
	sqlGetCustomer  = query("get_customer")
	sqlInsertQuote  = query("insert_rate_quote")
	sqlGetQuote     = query("get_rate_quote")
)

func scanSettings(row pgx.Row) (Settings, error) {
	var s Settings
	var metal, mode, mt string
	err := row.Scan(&metal, &mode, &s.FixedRatePaiseG, &mt, &s.MarginValue, &s.GSTEnabled, &s.GSTBps,
		&s.WeekendTrading, &s.MinPurchasePaise, &s.MaxTxnNoKYCPaise, &s.MaxTxnFullKYCPaise)
	s.Metal, s.Mode, s.MarginType = Metal(metal), Mode(mode), MarginType(mt)
	return s, err
}

// Settings implements Store.
func (p PGStore) Settings(ctx context.Context, m Metal) (Settings, error) {
	var out Settings
	err := p.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		out, err = scanSettings(tx.QueryRow(ctx, sqlGetSettings, string(m)))
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Settings{}, ErrNoSettings
	}
	return out, err
}

// AllSettings implements Store.
func (p PGStore) AllSettings(ctx context.Context) ([]Settings, error) {
	var out []Settings
	err := p.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, sqlListSettings)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			s, err := scanSettings(rows)
			if err != nil {
				return err
			}
			out = append(out, s)
		}
		return rows.Err()
	})
	return out, err
}

// Customer implements Store.
func (p PGStore) Customer(ctx context.Context, customerUUID string) (Customer, error) {
	var c Customer
	cu, perr := uuid.Parse(customerUUID)
	if perr != nil {
		return Customer{}, ErrCustomerNotFound // not a uuid, so no such customer; the query casts to uuid
	}
	customerUUID = cu.String()
	err := p.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var tier string
		if err := tx.QueryRow(ctx, sqlGetCustomer, customerUUID).
			Scan(&c.ID, &c.UUID, &tier); err != nil {
			return err
		}
		c.KYC = KYCTier(tier)
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Customer{}, ErrCustomerNotFound
	}
	return c, err
}

// SaveQuote implements Store. It returns the public uuid of the new quote.
func (p PGStore) SaveQuote(ctx context.Context, customerID int64, q Quote) (string, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return "", db.ErrNoTenant
	}
	var id string
	err := p.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return tx.QueryRow(ctx, sqlInsertQuote,
			tenantID, customerID, string(q.Metal), string(q.Breakdown.Mode), q.Breakdown.BaseRatePaiseG,
			q.Breakdown.MarginPaiseG, q.Breakdown.GSTPaiseG, q.Breakdown.FinalRatePaiseG, q.AmountPaise, q.QuantityMg,
			q.GSTBps, string(q.MarginType), q.MarginValue, q.CreatedAt, q.ExpiresAt).Scan(&id)
	})
	if err != nil {
		return "", fmt.Errorf("pricing: save quote: %w", err)
	}
	return id, nil
}

// Quote implements Store. A quote belongs to its customer: another customer's uuid finds nothing.
func (p PGStore) Quote(ctx context.Context, customerID int64, quoteUUID string) (Quote, error) {
	var q Quote
	qu, perr := uuid.Parse(quoteUUID)
	if perr != nil {
		return Quote{}, ErrQuoteNotFound
	}
	quoteUUID = qu.String()
	err := p.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var metal, mode, mt string
		var created, expires time.Time
		err := tx.QueryRow(ctx, sqlGetQuote, quoteUUID, customerID).
			Scan(&q.UUID, &metal, &mode, &q.Breakdown.BaseRatePaiseG, &q.Breakdown.MarginPaiseG, &q.Breakdown.GSTPaiseG,
				&q.Breakdown.FinalRatePaiseG, &q.AmountPaise, &q.QuantityMg, &q.GSTBps, &mt, &q.MarginValue,
				&created, &expires, &q.CustomerUUID)
		q.Metal, q.Breakdown.Mode, q.MarginType = Metal(metal), Mode(mode), MarginType(mt)
		q.CreatedAt, q.ExpiresAt = created, expires
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Quote{}, ErrQuoteNotFound
	}
	return q, err
}
