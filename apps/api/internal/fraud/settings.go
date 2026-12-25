package fraud

import (
	"errors"
	"fmt"
)

// ErrBadSettings is returned for limits that are not acceptable. The message names the field.
var ErrBadSettings = errors.New("fraud: invalid settings")

// Settings are the limits of one tenant. A tenant that never saved any runs on Defaults (version 0). A save is a
// new version; old versions are kept, and every flag records the version it was raised under.
type Settings struct {
	Velocity   VelocitySettings   `json:"velocity"`
	Withdrawal WithdrawalSettings `json:"withdrawal"`
	Duplicates DuplicateSettings  `json:"duplicates"`
}

// VelocitySettings limit how fast one customer may move money.
type VelocitySettings struct {
	Enabled bool `json:"enabled"`
	// WindowMinutes and MaxTransactions: more than MaxTransactions money movements inside the last WindowMinutes raises a flag.
	WindowMinutes   int `json:"window_minutes"`
	MaxTransactions int `json:"max_transactions"`
	// MaxDailyBuyPaise: more than this bought in one IST day raises a flag.
	MaxDailyBuyPaise int64 `json:"max_daily_buy_paise"`
	// MaxDailyWithdrawalRequests: more redemption requests than this in one IST day raises a flag on the request.
	MaxDailyWithdrawalRequests int `json:"max_daily_withdrawal_requests"`
	// HoldWithdrawals puts the request over the limit on hold until a person reviews the flag.
	HoldWithdrawals bool `json:"hold_withdrawals"`
}

// WithdrawalSettings define an unusual redemption request.
type WithdrawalSettings struct {
	Enabled bool `json:"enabled"`
	// GoldLargeMg and SilverLargeMg: a single request of at least this much is unusual.
	GoldLargeMg   int64 `json:"gold_large_mg"`
	SilverLargeMg int64 `json:"silver_large_mg"`
	// RecentBuyHours and RecentBuyPercent: asking to take out at least RecentBuyPercent of the metal bought in the last
	// RecentBuyHours is unusual (buy and cash out).
	RecentBuyHours   int `json:"recent_buy_hours"`
	RecentBuyPercent int `json:"recent_buy_percent"`
	// Hold puts an unusual request on hold until a person reviews the flag.
	Hold bool `json:"hold"`
}

// DuplicateSettings control the duplicate account scan.
type DuplicateSettings struct {
	Enabled bool `json:"enabled"`
	// LookbackHours: customers that joined or were verified inside this window are compared with the others.
	LookbackHours int `json:"lookback_hours"`
}

// Defaults are the limits of a tenant that set none. They are deliberately loose: a flag is for a person to look at.
func Defaults() Settings {
	return Settings{
		Velocity: VelocitySettings{Enabled: true, WindowMinutes: 60, MaxTransactions: 10, MaxDailyBuyPaise: 50_000_000,
			MaxDailyWithdrawalRequests: 3, HoldWithdrawals: true},
		Withdrawal: WithdrawalSettings{Enabled: true, GoldLargeMg: 100_000, SilverLargeMg: 5_000_000, RecentBuyHours: 24,
			RecentBuyPercent: 80, Hold: true},
		Duplicates: DuplicateSettings{Enabled: true, LookbackHours: 48},
	}
}

// Validate refuses limits that would make no sense or could silence a rule by accident.
func (s Settings) Validate() error {
	v, w, d := s.Velocity, s.Withdrawal, s.Duplicates
	switch {
	case v.WindowMinutes < 1 || v.WindowMinutes > 1440:
		return fmt.Errorf("%w: velocity.window_minutes must be between 1 and 1440", ErrBadSettings)
	case v.MaxTransactions < 1 || v.MaxTransactions > 10_000:
		return fmt.Errorf("%w: velocity.max_transactions must be between 1 and 10000", ErrBadSettings)
	case v.MaxDailyBuyPaise < 1 || v.MaxDailyBuyPaise > 1_000_000_000_000:
		return fmt.Errorf("%w: velocity.max_daily_buy_paise must be between 1 and 1000000000000", ErrBadSettings)
	case v.MaxDailyWithdrawalRequests < 1 || v.MaxDailyWithdrawalRequests > 1000:
		return fmt.Errorf("%w: velocity.max_daily_withdrawal_requests must be between 1 and 1000", ErrBadSettings)
	case w.GoldLargeMg < 1 || w.GoldLargeMg > 10_000_000_000:
		return fmt.Errorf("%w: withdrawal.gold_large_mg must be between 1 and 10000000000", ErrBadSettings)
	case w.SilverLargeMg < 1 || w.SilverLargeMg > 10_000_000_000:
		return fmt.Errorf("%w: withdrawal.silver_large_mg must be between 1 and 10000000000", ErrBadSettings)
	case w.RecentBuyHours < 1 || w.RecentBuyHours > 720:
		return fmt.Errorf("%w: withdrawal.recent_buy_hours must be between 1 and 720", ErrBadSettings)
	case w.RecentBuyPercent < 1 || w.RecentBuyPercent > 100:
		return fmt.Errorf("%w: withdrawal.recent_buy_percent must be between 1 and 100", ErrBadSettings)
	case d.LookbackHours < 1 || d.LookbackHours > 8760:
		return fmt.Errorf("%w: duplicates.lookback_hours must be between 1 and 8760", ErrBadSettings)
	}
	return nil
}
