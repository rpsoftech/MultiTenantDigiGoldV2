package vendorapp

import (
	"errors"
	"fmt"
	"strconv"
)

// A rate far from the last published one is more likely a wrong unit or a bad message than a real move, and it would
// price customers and vendor orders at once. Limits are in basis points (500 is 5 percent).
const (
	DefaultGoldMaxJumpBP   = 500
	DefaultSilverMaxJumpBP = 1000
	// MaxJumpBPSetting is the widest limit that can be set. A wider one would hardly guard anything.
	MaxJumpBPSetting = 5000
	basisPoints      = 10_000
)

// ErrRateJump marks a rate refused for being too far from the last one. The error is a *RateJumpError.
var ErrRateJump = errors.New("vendor: rate is too far from the last published rate")

// RateJumpError says what was compared, so a person can judge it.
type RateJumpError struct {
	Metal      string
	LastPaiseG int64
	RatePaiseG int64
	LimitBP    int64
}

func (e *RateJumpError) Error() string { return ErrRateJump.Error() }

// Is makes errors.Is(err, ErrRateJump) true.
func (e *RateJumpError) Is(target error) bool { return target == ErrRateJump }

// JumpLimits is the largest change from the last published rate, per metal, that needs no confirmation.
// Zero means the default, so a service built without settings is still guarded.
type JumpLimits struct {
	GoldBP, SilverBP int64
}

func (l JumpLimits) of(metal string) int64 {
	bp, def := l.GoldBP, int64(DefaultGoldMaxJumpBP)
	if metal == Silver {
		bp, def = l.SilverBP, DefaultSilverMaxJumpBP
	}
	if bp <= 0 {
		return def
	}
	return bp
}

// check refuses next when it differs from last by more than the limit. A change of exactly the limit passes.
// Both rates are at most MaxRatePaiseG and the limit at most MaxJumpBPSetting, so neither product overflows int64.
func (l JumpLimits) check(metal string, last, next int64) *RateJumpError {
	diff := next - last
	if diff < 0 {
		diff = -diff
	}
	limit := l.of(metal)
	if diff*basisPoints <= last*limit {
		return nil
	}
	return &RateJumpError{Metal: metal, LastPaiseG: last, RatePaiseG: next, LimitBP: limit}
}

// parseJumpBP reads one limit setting.
func parseJumpBP(name, value string) (int64, error) {
	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n <= 0 || n > MaxJumpBPSetting {
		return 0, fmt.Errorf("%s: want a whole number of basis points from 1 to %d, got %q", name, MaxJumpBPSetting, value)
	}
	return n, nil
}
