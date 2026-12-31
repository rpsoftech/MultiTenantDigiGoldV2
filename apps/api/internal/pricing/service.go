package pricing

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Quote lock bounds. The lock is 2 to 3 minutes; the default sits in the middle.
const (
	MinQuoteTTL     = 2 * time.Minute
	MaxQuoteTTL     = 3 * time.Minute
	DefaultQuoteTTL = 150 * time.Second
	// DefaultMaxRateAge is how old a vendor rate may be while the market is open.
	DefaultMaxRateAge = 30 * time.Second
	// MaxClosedRateAge is how old the last rate may be when a tenant trades through a closed market.
	MaxClosedRateAge = 96 * time.Hour
)

// Service prices and locks quotes. Every method needs a tenant in the context (db.WithTenantID).
type Service struct {
	Store Store
	Rates RateSource
	Now   func() time.Time
	// QuoteTTL is the lock length, clamped to 2 to 3 minutes. Zero means the default.
	QuoteTTL time.Duration
	// MaxRateAge is the freshest a vendor rate must be while the market is open. Zero means the default.
	MaxRateAge time.Duration
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) ttl() time.Duration {
	switch {
	case s.QuoteTTL == 0:
		return DefaultQuoteTTL
	case s.QuoteTTL < MinQuoteTTL:
		return MinQuoteTTL
	case s.QuoteTTL > MaxQuoteTTL:
		return MaxQuoteTTL
	}
	return s.QuoteTTL
}

func (s *Service) maxAge() time.Duration {
	if s.MaxRateAge <= 0 {
		return DefaultMaxRateAge
	}
	return s.MaxRateAge
}

// vendorRate returns the vendor rate to price with, or why there is none. Fixed mode needs no vendor rate and
// trades whenever the tenant likes.
//
// Dynamic and market open: the rate must be fresh. Dynamic and market closed: only a tenant with weekend trading
// may sell, at the last known rate. If the market state is missing the rate service is down and dynamic trading stops.
func (s *Service) vendorRate(ctx context.Context, set Settings) (int64, error) {
	if set.Mode == Fixed {
		return 0, nil
	}
	mkt, ok, err := s.Rates.Market(ctx)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, fmt.Errorf("%w: market state unknown", ErrRatesUnavailable)
	}
	vr, ok, err := s.Rates.Vendor(ctx, set.Metal)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, fmt.Errorf("%w: no rate for %s", ErrRatesUnavailable, set.Metal)
	}
	age := s.now().Sub(vr.AsOf)
	if mkt.Open {
		if age > s.maxAge() {
			return 0, fmt.Errorf("%w: %s old", ErrStaleRate, age.Round(time.Second))
		}
		return vr.RatePaiseG, nil
	}
	if !set.WeekendTrading {
		return 0, fmt.Errorf("%w: %s", ErrMarketClosed, mkt.Reason)
	}
	if age > MaxClosedRateAge {
		return 0, fmt.Errorf("%w: %s old", ErrStaleRate, age.Round(time.Hour))
	}
	return vr.RatePaiseG, nil
}

// Price is the current price per gram of one metal for the tenant in ctx.
type Price struct {
	Metal     Metal
	Breakdown Breakdown
	// Err is why no price can be given right now, for example a closed market. Nil means the price is good.
	Err error
}

// Prices returns the display price of every metal the tenant has configured. Display only: a purchase needs a
// quote. A metal that cannot be priced right now is returned with Err set rather than failing the whole call.
func (s *Service) Prices(ctx context.Context) ([]Price, error) {
	all, err := s.Store.AllSettings(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]Price, 0, len(all))
	for _, set := range all {
		p := Price{Metal: set.Metal}
		vr, err := s.vendorRate(ctx, set)
		if err == nil {
			p.Breakdown, err = Compute(set, vr)
		}
		p.Err = err
		out = append(out, p)
	}
	return out, nil
}

// QuoteRequest asks for a locked price. Give exactly one of AmountPaise (spend this much) or QuantityMg (buy this much).
type QuoteRequest struct {
	CustomerUUID string
	Metal        Metal
	AmountPaise  int64
	QuantityMg   int64
}

// CreateQuote recomputes the price on the server, checks the limits and locks it for the lock period.
func (s *Service) CreateQuote(ctx context.Context, req QuoteRequest) (Quote, error) {
	if !req.Metal.Valid() {
		return Quote{}, ErrBadMetal
	}
	if (req.AmountPaise > 0) == (req.QuantityMg > 0) || req.AmountPaise < 0 || req.QuantityMg < 0 {
		return Quote{}, ErrBadRequest
	}
	cust, err := s.Store.Customer(ctx, req.CustomerUUID)
	if err != nil {
		return Quote{}, err
	}
	set, err := s.Store.Settings(ctx, req.Metal)
	if err != nil {
		return Quote{}, err
	}
	vr, err := s.vendorRate(ctx, set)
	if err != nil {
		return Quote{}, err
	}
	b, err := Compute(set, vr)
	if err != nil {
		return Quote{}, err
	}
	amount, qty := req.AmountPaise, req.QuantityMg
	if amount > 0 {
		if qty, err = QuantityForAmount(amount, b.FinalRatePaiseG); err != nil {
			return Quote{}, err
		}
	} else if amount, err = AmountForQuantity(qty, b.FinalRatePaiseG); err != nil {
		return Quote{}, err
	}
	if err := CheckLimits(set, cust.KYC, amount); err != nil {
		return Quote{}, err
	}
	if set.Mode == Dynamic && qty > MaxOrderQuantityMg {
		return Quote{}, fmt.Errorf("%w: limit %d mg", ErrOverOrderLimit, MaxOrderQuantityMg)
	}
	now := s.now().UTC()
	q := Quote{
		Metal: req.Metal, Breakdown: b, GSTBps: gstBps(set), MarginType: marginType(set), MarginValue: marginValue(set),
		AmountPaise: amount, QuantityMg: qty, CreatedAt: now, ExpiresAt: now.Add(s.ttl()), CustomerUUID: cust.UUID,
	}
	if q.UUID, err = s.Store.SaveQuote(ctx, cust.ID, q); err != nil {
		return Quote{}, err
	}
	return q, nil
}

// GetQuote loads a customer's quote. An expired quote is returned together with ErrQuoteExpired so a caller can
// show what lapsed. A purchase must call this, then recompute with CreateQuote's rules, never trust the stored price alone.
func (s *Service) GetQuote(ctx context.Context, customerUUID, quoteUUID string) (Quote, error) {
	cust, err := s.Store.Customer(ctx, customerUUID)
	if err != nil {
		return Quote{}, err
	}
	q, err := s.Store.Quote(ctx, cust.ID, quoteUUID)
	if err != nil {
		return Quote{}, err
	}
	if q.Expired(s.now()) {
		return q, ErrQuoteExpired
	}
	return q, nil
}

// IsClientError reports whether err is the caller's doing rather than a server fault.
func IsClientError(err error) bool {
	for _, e := range []error{ErrBadMetal, ErrBadRequest, ErrTooLarge, ErrTooSmall, ErrBelowMinimum, ErrKYCRequired,
		ErrOverLimit, ErrOverOrderLimit, ErrMarketClosed, ErrQuoteNotFound, ErrQuoteExpired, ErrCustomerNotFound, ErrNoSettings} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

func gstBps(s Settings) int64 {
	if s.GSTEnabled {
		return s.GSTBps
	}
	return 0
}

func marginType(s Settings) MarginType {
	if s.Mode == Fixed {
		return MarginNone
	}
	return s.MarginType
}

func marginValue(s Settings) int64 {
	if s.Mode == Fixed || s.MarginType == MarginNone {
		return 0
	}
	return s.MarginValue
}
