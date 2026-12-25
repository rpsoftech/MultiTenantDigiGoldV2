// Package pricing is the single source of truth for prices.
//
// A price per gram is the vendor rate (dynamic mode) or the tenant's fixed rate, plus a margin, plus optional
// GST on the sum. Money is integer paise and metal is integer milligrams. Every division rounds in a stated
// direction, never through floating point. Clients may display prices; they never decide them.
package pricing

import (
	"errors"
	"time"
)

// Metal is a traded metal.
type Metal string

const (
	Gold   Metal = "gold"
	Silver Metal = "silver"
)

// Valid reports whether m is a known metal.
func (m Metal) Valid() bool { return m == Gold || m == Silver }

// Mode is how a tenant prices a metal.
type Mode string

const (
	// Dynamic follows the vendor rate and triggers a vendor auto-purchase, so the tenant carries no rate risk.
	Dynamic Mode = "dynamic"
	// Fixed is set by the tenant, has no auto-purchase and the tenant bears the risk.
	Fixed Mode = "fixed"
)

// MarginType is how the margin is expressed.
type MarginType string

const (
	MarginNone        MarginType = "none"
	MarginFixedAmount MarginType = "fixed_amount" // paise per gram
	MarginPercent     MarginType = "percent"      // basis points, 100 = 1%
)

// KYCTier is how far a customer is verified.
type KYCTier string

const (
	KYCNone KYCTier = "none"
	KYCFull KYCTier = "full"
)

// MaxOrderQuantityMg is the most metal one sale at a dynamic price may carry: 100 kg, the most the vendor takes in one
// order (MaxQuantityMg in the vendor service). Every sale is covered by one vendor order, so a larger one would leave
// the shop with the rate risk. A fixed price sale buys nothing from the vendor and has no such limit.
const MaxOrderQuantityMg int64 = 100_000_000

// Settings is one tenant's pricing for one metal. It mirrors a pricing_settings row.
type Settings struct {
	Metal           Metal
	Mode            Mode
	FixedRatePaiseG int64 // used only in Fixed mode, before GST
	MarginType      MarginType
	MarginValue     int64 // paise per gram, or basis points
	GSTEnabled      bool
	GSTBps          int64 // 300 = 3%
	// WeekendTrading lets a dynamic tenant sell at the last known rate while the market is closed.
	WeekendTrading     bool
	MinPurchasePaise   int64
	MaxTxnNoKYCPaise   int64 // 0 = no limit
	MaxTxnFullKYCPaise int64 // 0 = no limit
}

// Breakdown is a price per gram split into its parts. Final = Base + Margin + GST.
type Breakdown struct {
	Mode            Mode
	BaseRatePaiseG  int64
	MarginPaiseG    int64
	GSTPaiseG       int64
	FinalRatePaiseG int64
}

// Quote is a locked price for one customer.
type Quote struct {
	UUID         string
	Metal        Metal
	Breakdown    Breakdown
	GSTBps       int64
	MarginType   MarginType
	MarginValue  int64
	AmountPaise  int64 // what the customer pays, GST included
	QuantityMg   int64 // metal credited
	CreatedAt    time.Time
	ExpiresAt    time.Time
	CustomerUUID string
}

// Expired reports whether the lock has run out at t.
func (q Quote) Expired(t time.Time) bool { return !t.Before(q.ExpiresAt) }

// Errors returned by the engine.
var (
	ErrBadMetal         = errors.New("pricing: unknown metal")
	ErrBadSettings      = errors.New("pricing: invalid pricing settings")
	ErrNoSettings       = errors.New("pricing: no pricing configured for this metal")
	ErrBadRequest       = errors.New("pricing: give exactly one of amount or quantity, above zero")
	ErrTooLarge         = errors.New("pricing: amount or quantity too large")
	ErrTooSmall         = errors.New("pricing: amount buys less than one milligram")
	ErrBelowMinimum     = errors.New("pricing: below the minimum purchase")
	ErrKYCRequired      = errors.New("pricing: complete KYC to buy this much")
	ErrOverLimit        = errors.New("pricing: above the per-transaction limit")
	ErrOverOrderLimit   = errors.New("pricing: above the largest single order")
	ErrMarketClosed     = errors.New("pricing: market is closed")
	ErrStaleRate        = errors.New("pricing: vendor rate is stale")
	ErrRatesUnavailable = errors.New("pricing: vendor rate is unavailable")
	ErrQuoteNotFound    = errors.New("pricing: quote not found")
	ErrQuoteExpired     = errors.New("pricing: quote expired")
	ErrCustomerNotFound = errors.New("pricing: customer not found")
)
