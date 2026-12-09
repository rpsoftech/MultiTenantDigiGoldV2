package pricing

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing/pricingdb"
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

func toSettings(metal, mode, mt string, fixed, margin int64, gstEnabled bool, gstBps int32, weekend bool,
	minPurchase, maxNoKYC, maxFullKYC int64) Settings {
	return Settings{
		Metal: Metal(metal), Mode: Mode(mode), MarginType: MarginType(mt), FixedRatePaiseG: fixed, MarginValue: margin,
		GSTEnabled: gstEnabled, GSTBps: int64(gstBps), WeekendTrading: weekend, MinPurchasePaise: minPurchase,
		MaxTxnNoKYCPaise: maxNoKYC, MaxTxnFullKYCPaise: maxFullKYC,
	}
}

// Settings implements Store.
func (p PGStore) Settings(ctx context.Context, m Metal) (Settings, error) {
	var out Settings
	err := p.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r, err := pricingdb.New(tx).GetPricingSettings(ctx, pricingdb.MetalT(m))
		if err != nil {
			return err
		}
		out = toSettings(r.Metal, r.PriceMode, r.MarginType, r.FixedRatePaiseG, r.MarginValue, r.GstEnabled, r.GstBps,
			r.WeekendTrading, r.MinPurchasePaise, r.MaxTxnPaiseNoKyc, r.MaxTxnPaiseFullKyc)
		return nil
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
		rows, err := pricingdb.New(tx).ListPricingSettings(ctx)
		if err != nil {
			return err
		}
		for _, r := range rows {
			out = append(out, toSettings(r.Metal, r.PriceMode, r.MarginType, r.FixedRatePaiseG, r.MarginValue, r.GstEnabled,
				r.GstBps, r.WeekendTrading, r.MinPurchasePaise, r.MaxTxnPaiseNoKyc, r.MaxTxnPaiseFullKyc))
		}
		return nil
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
		r, err := pricingdb.New(tx).GetCustomerByUUID(ctx, customerUUID)
		if err != nil {
			return err
		}
		c.ID, c.UUID, c.KYC = r.ID, r.Uuid, KYCTier(r.KycTier)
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
		var err error
		id, err = pricingdb.New(tx).InsertRateQuote(ctx, pricingdb.InsertRateQuoteParams{
			TenantID: tenantID, CustomerID: customerID, Metal: pricingdb.MetalT(q.Metal),
			PriceMode: pricingdb.PriceModeT(q.Breakdown.Mode), BaseRatePaiseG: q.Breakdown.BaseRatePaiseG,
			MarginPaiseG: q.Breakdown.MarginPaiseG, GstPaiseG: q.Breakdown.GSTPaiseG,
			FinalRatePaiseG: q.Breakdown.FinalRatePaiseG, AmountPaise: q.AmountPaise, QuantityMg: q.QuantityMg,
			GstBps: int32(q.GSTBps), MarginType: pricingdb.MarginTypeT(q.MarginType), MarginValue: q.MarginValue,
			CreatedAt: q.CreatedAt, ExpiresAt: q.ExpiresAt})
		return err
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
		r, err := pricingdb.New(tx).GetRateQuote(ctx, pricingdb.GetRateQuoteParams{QuoteUuid: quoteUUID, CustomerID: customerID})
		if err != nil {
			return err
		}
		q.UUID, q.CustomerUUID = r.Uuid, r.CustomerUuid
		q.Metal, q.Breakdown.Mode, q.MarginType = Metal(r.Metal), Mode(r.PriceMode), MarginType(r.MarginType)
		q.Breakdown.BaseRatePaiseG, q.Breakdown.MarginPaiseG, q.Breakdown.GSTPaiseG = r.BaseRatePaiseG, r.MarginPaiseG, r.GstPaiseG
		q.Breakdown.FinalRatePaiseG, q.AmountPaise, q.QuantityMg = r.FinalRatePaiseG, r.AmountPaise, r.QuantityMg
		q.GSTBps, q.MarginValue, q.CreatedAt, q.ExpiresAt = int64(r.GstBps), r.MarginValue, r.CreatedAt, r.ExpiresAt
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Quote{}, ErrQuoteNotFound
	}
	return q, err
}
