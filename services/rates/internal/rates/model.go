// Package rates ingests vendor rates, caches them in Redis and fans them out to tenants over Socket.IO.
//
// Rates are integer paise per gram. There is no floating point anywhere on the money path.
package rates

import (
	"errors"
	"fmt"
	"time"
)

// Metal is a traded metal.
type Metal string

const (
	Gold   Metal = "gold"
	Silver Metal = "silver"
)

// Metals lists every traded metal in a stable order.
var Metals = []Metal{Gold, Silver}

// Valid reports whether m is a known metal.
func (m Metal) Valid() bool { return m == Gold || m == Silver }

// Redis keys. The API reads the same keys, see apps/api/internal/pricing.
const (
	KeyRatePrefix = "rates:latest:"  // + metal, JSON Rate
	KeyAsOfPrefix = "rates:asof:"    // + metal, as_of in unix microseconds, written with the rate so a compare and set is atomic
	KeyMarket     = "rates:market"   // JSON Market, refreshed by the service with a short TTL
	KeyHolidays   = "rates:holidays" // set of YYYY-MM-DD, added by operators at runtime
)

// Rate is the latest vendor rate for a metal.
type Rate struct {
	Metal      Metal     `json:"metal"`
	RatePaiseG int64     `json:"rate_paise_g"`
	AsOf       time.Time `json:"as_of"`
}

// Validation limits for an incoming rate, in paise per gram. They stop a bad feed from poisoning prices.
const (
	maxRatePaiseG = 100_000_000 // 10 lakh rupees per gram
	maxFutureSkew = 5 * time.Second
)

// Errors returned by Rate.Validate and the ingestor.
var (
	ErrBadMetal = errors.New("rates: unknown metal")
	ErrBadRate  = errors.New("rates: rate out of range")
	ErrBadTime  = errors.New("rates: as_of is in the future")
	ErrOlder    = errors.New("rates: rate is older than the stored one")
)

// Validate checks the rate against now.
func (r Rate) Validate(now time.Time) error {
	switch {
	case !r.Metal.Valid():
		return fmt.Errorf("%w: %q", ErrBadMetal, r.Metal)
	case r.RatePaiseG <= 0 || r.RatePaiseG > maxRatePaiseG:
		return fmt.Errorf("%w: %d", ErrBadRate, r.RatePaiseG)
	case r.AsOf.After(now.Add(maxFutureSkew)):
		return ErrBadTime
	}
	return nil
}

// Market is whether trading is open.
type Market struct {
	Open      bool       `json:"open"`
	Reason    string     `json:"reason"` // open, weekend, holiday or after_hours
	NextOpen  *time.Time `json:"next_open,omitempty"`
	UpdatedAt time.Time  `json:"updated_at"`
}
