package pricing

import (
	"context"
	"errors"
	"fmt"
	"time"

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

const settingsCols = `metal::text, price_mode::text, COALESCE(fixed_rate_paise_g, 0), margin_type::text, margin_value,
	gst_enabled, gst_bps, weekend_trading, min_purchase_paise, max_txn_paise_no_kyc, max_txn_paise_full_kyc`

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
		out, err = scanSettings(tx.QueryRow(ctx, `SELECT `+settingsCols+` FROM pricing_settings WHERE metal = $1::metal_t`, string(m)))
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
		rows, err := tx.Query(ctx, `SELECT `+settingsCols+` FROM pricing_settings ORDER BY metal`)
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
	err := p.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var tier string
		if err := tx.QueryRow(ctx, `SELECT id, uuid::text, kyc_tier::text FROM customers WHERE uuid::text = $1`, customerUUID).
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
		return tx.QueryRow(ctx, `INSERT INTO rate_quotes (tenant_id, customer_id, metal, price_mode, base_rate_paise_g,
				margin_paise_g, gst_paise_g, final_rate_paise_g, amount_paise, quantity_mg, gst_bps, margin_type, margin_value,
				created_at, expires_at)
			VALUES ($1, $2, $3::metal_t, $4::price_mode_t, $5, $6, $7, $8, $9, $10, $11, $12::margin_type_t, $13, $14, $15)
			RETURNING uuid::text`,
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
	err := p.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var metal, mode, mt string
		var created, expires time.Time
		err := tx.QueryRow(ctx, `SELECT q.uuid::text, q.metal::text, q.price_mode::text, q.base_rate_paise_g, q.margin_paise_g,
				q.gst_paise_g, q.final_rate_paise_g, q.amount_paise, q.quantity_mg, q.gst_bps, q.margin_type::text, q.margin_value,
				q.created_at, q.expires_at, c.uuid::text
			FROM rate_quotes q JOIN customers c ON c.id = q.customer_id
			WHERE q.uuid::text = $1 AND q.customer_id = $2`, quoteUUID, customerID).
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
