package sip

import (
	"context"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
)

// Calendar tells whether a day is a market holiday. Fixed price tenants do not debit on holidays.
type Calendar interface {
	// IsHoliday answers for the India day of at. known is false when the answer cannot be given right now; the
	// debit then waits and is asked again.
	IsHoliday(ctx context.Context, at time.Time) (holiday, known bool, err error)
}

// MarketCalendar reads the market state the rate service publishes. That state describes the present moment only,
// so it answers for the current India day and reports "unknown" for any other day.
type MarketCalendar struct {
	Rates pricing.RateSource
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
}

// IsHoliday implements Calendar.
func (m MarketCalendar) IsHoliday(ctx context.Context, at time.Time) (bool, bool, error) {
	now := time.Now()
	if m.Now != nil {
		now = m.Now()
	}
	if !sameDay(now, at) {
		return false, false, nil
	}
	st, ok, err := m.Rates.Market(ctx)
	if err != nil {
		return false, false, err
	}
	if !ok {
		return false, false, nil
	}
	return !st.Open && st.Reason == "holiday", true, nil
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.In(IST).Date()
	by, bm, bd := b.In(IST).Date()
	return ay == by && am == bm && ad == bd
}

// FixedCalendar is a Calendar for tests: a set of India days (YYYY-MM-DD) that are holidays.
type FixedCalendar map[string]bool

// IsHoliday implements Calendar.
func (f FixedCalendar) IsHoliday(_ context.Context, at time.Time) (bool, bool, error) {
	return f[at.In(IST).Format("2006-01-02")], true, nil
}
