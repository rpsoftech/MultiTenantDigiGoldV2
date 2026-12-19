package pricing

import (
	"fmt"
	"math"
)

// Bounds that keep every multiplication below inside int64.
const (
	maxRatePaiseG  = 100_000_000       // Rs 10 lakh a gram
	maxAmountPaise = 1_000_000_000_000 // Rs 1,000 crore
	maxQuantityMg  = 10_000_000_000    // 10 tonnes
	maxMarginBps   = 100_000           // 1000%
	mgPerGram      = 1000
)

// roundDiv divides rounding half up. n and d are positive.
func roundDiv(n, d int64) int64 { return (n + d/2) / d }

// Validate checks that the settings are usable.
func (s Settings) Validate() error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("%w: %s", ErrBadSettings, fmt.Sprintf(format, a...))
	}
	switch {
	case !s.Metal.Valid():
		return bad("metal %q", s.Metal)
	case s.Mode != Dynamic && s.Mode != Fixed:
		return bad("mode %q", s.Mode)
	case s.Mode == Fixed && (s.FixedRatePaiseG <= 0 || s.FixedRatePaiseG > maxRatePaiseG):
		return bad("fixed rate %d", s.FixedRatePaiseG)
	case s.MarginType != MarginNone && s.MarginType != MarginFixedAmount && s.MarginType != MarginPercent:
		return bad("margin type %q", s.MarginType)
	case s.MarginValue < 0 || (s.MarginType == MarginPercent && s.MarginValue > maxMarginBps),
		s.MarginType == MarginFixedAmount && s.MarginValue > maxRatePaiseG:
		return bad("margin value %d", s.MarginValue)
	case s.GSTBps < 0 || s.GSTBps > 10_000:
		return bad("gst bps %d", s.GSTBps)
	case s.MinPurchasePaise < 0, s.MaxTxnNoKYCPaise < 0, s.MaxTxnFullKYCPaise < 0:
		return bad("negative limit")
	}
	return nil
}

// Compute prices one gram. vendorRatePaiseG is ignored in Fixed mode.
//
// Dynamic: base is the vendor rate. Margin is a fixed paise amount, or a percent of the base rounded half up.
// Fixed: base is the tenant's rate and no margin applies, because the tenant already chose the price.
// In both modes GST, when enabled, is charged on base plus margin and rounded half up.
func Compute(s Settings, vendorRatePaiseG int64) (Breakdown, error) {
	if err := s.Validate(); err != nil {
		return Breakdown{}, err
	}
	b := Breakdown{Mode: s.Mode}
	if s.Mode == Fixed {
		b.BaseRatePaiseG = s.FixedRatePaiseG
	} else {
		if vendorRatePaiseG <= 0 || vendorRatePaiseG > maxRatePaiseG {
			return Breakdown{}, fmt.Errorf("%w: vendor rate %d", ErrRatesUnavailable, vendorRatePaiseG)
		}
		b.BaseRatePaiseG = vendorRatePaiseG
		switch s.MarginType {
		case MarginFixedAmount:
			b.MarginPaiseG = s.MarginValue
		case MarginPercent:
			b.MarginPaiseG = roundDiv(b.BaseRatePaiseG*s.MarginValue, 10_000)
		}
	}
	if s.GSTEnabled {
		b.GSTPaiseG = roundDiv((b.BaseRatePaiseG+b.MarginPaiseG)*s.GSTBps, 10_000)
	}
	b.FinalRatePaiseG = b.BaseRatePaiseG + b.MarginPaiseG + b.GSTPaiseG
	return b, nil
}

// QuantityForAmount is the metal a customer gets for a payment: rounded down to a whole milligram.
func QuantityForAmount(amountPaise, finalRatePaiseG int64) (int64, error) {
	if amountPaise <= 0 || finalRatePaiseG <= 0 {
		return 0, ErrBadRequest
	}
	if amountPaise > maxAmountPaise {
		return 0, ErrTooLarge
	}
	mg := amountPaise * mgPerGram / finalRatePaiseG
	if mg == 0 {
		return 0, ErrTooSmall
	}
	return mg, nil
}

// AmountForQuantity is the payment for a metal quantity: rounded up to a whole paisa.
func AmountForQuantity(quantityMg, finalRatePaiseG int64) (int64, error) {
	if quantityMg <= 0 || finalRatePaiseG <= 0 {
		return 0, ErrBadRequest
	}
	if quantityMg > maxQuantityMg {
		return 0, ErrTooLarge
	}
	// quantityMg * rate must fit in int64 before it is rounded up to a whole paisa.
	if quantityMg > (math.MaxInt64-(mgPerGram-1))/finalRatePaiseG {
		return 0, ErrTooLarge
	}
	return (quantityMg*finalRatePaiseG + mgPerGram - 1) / mgPerGram, nil
}

// CheckLimits enforces the minimum purchase and the per-transaction limit for the customer's KYC tier.
// A customer with no KYC who exceeds the no-KYC limit gets ErrKYCRequired when full KYC would allow the amount,
// and ErrOverLimit when nothing would.
func CheckLimits(s Settings, tier KYCTier, amountPaise int64) error {
	if amountPaise < s.MinPurchasePaise {
		return fmt.Errorf("%w: minimum %d paise", ErrBelowMinimum, s.MinPurchasePaise)
	}
	over := func(limit int64) bool { return limit > 0 && amountPaise > limit }
	switch tier {
	case KYCFull:
		if over(s.MaxTxnFullKYCPaise) {
			return fmt.Errorf("%w: limit %d paise", ErrOverLimit, s.MaxTxnFullKYCPaise)
		}
	default:
		if over(s.MaxTxnNoKYCPaise) {
			if !over(s.MaxTxnFullKYCPaise) {
				return fmt.Errorf("%w: limit %d paise without KYC", ErrKYCRequired, s.MaxTxnNoKYCPaise)
			}
			return fmt.Errorf("%w: limit %d paise", ErrOverLimit, s.MaxTxnFullKYCPaise)
		}
	}
	return nil
}
