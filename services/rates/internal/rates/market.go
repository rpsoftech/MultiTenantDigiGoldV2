package rates

import (
	"fmt"
	"strings"
	"time"
)

// Calendar decides whether the market is open: weekdays between OpenAt and CloseAt local time, minus holidays.
type Calendar struct {
	Loc      *time.Location
	OpenAt   time.Duration // offset from local midnight
	CloseAt  time.Duration
	Holidays map[string]bool // YYYY-MM-DD in Loc
}

// DefaultCalendar is Monday to Friday 09:00 to 23:30 India time.
func DefaultCalendar() Calendar {
	loc, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		loc = time.FixedZone("IST", 5*3600+1800)
	}
	return Calendar{Loc: loc, OpenAt: 9 * time.Hour, CloseAt: 23*time.Hour + 30*time.Minute, Holidays: map[string]bool{}}
}

// ParseHolidays turns "2026-01-26,2026-08-15" into a holiday set.
func ParseHolidays(s string) (map[string]bool, error) {
	out := map[string]bool{}
	for _, d := range strings.Split(s, ",") {
		d = strings.TrimSpace(d)
		if d == "" {
			continue
		}
		if _, err := time.Parse("2006-01-02", d); err != nil {
			return nil, fmt.Errorf("rates: bad holiday %q: %w", d, err)
		}
		out[d] = true
	}
	return out, nil
}

func (c Calendar) day(t time.Time) string { return t.In(c.Loc).Format("2006-01-02") }

func (c Calendar) tradingDay(t time.Time, extra map[string]bool) bool {
	l := t.In(c.Loc)
	if l.Weekday() == time.Saturday || l.Weekday() == time.Sunday {
		return false
	}
	d := c.day(t)
	return !c.Holidays[d] && !extra[d]
}

// Status reports the market state at t. extra holds holidays added at runtime.
func (c Calendar) Status(t time.Time, extra map[string]bool) Market {
	m := Market{UpdatedAt: t}
	l := t.In(c.Loc)
	midnight := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, c.Loc)
	open, closeT := midnight.Add(c.OpenAt), midnight.Add(c.CloseAt)
	switch {
	case !c.tradingDay(t, extra):
		wd := l.Weekday()
		if wd == time.Saturday || wd == time.Sunday {
			m.Reason = "weekend"
		} else {
			m.Reason = "holiday"
		}
	case t.Before(open) || !t.Before(closeT):
		m.Reason = "after_hours"
	default:
		m.Open, m.Reason = true, "open"
		return m
	}
	n := c.nextOpen(t, extra)
	m.NextOpen = &n
	return m
}

func (c Calendar) nextOpen(t time.Time, extra map[string]bool) time.Time {
	l := t.In(c.Loc)
	for i := 0; i < 15; i++ {
		d := time.Date(l.Year(), l.Month(), l.Day()+i, 0, 0, 0, 0, c.Loc)
		open := d.Add(c.OpenAt)
		if open.After(t) && c.tradingDay(open, extra) {
			return open
		}
	}
	return t.Add(24 * time.Hour)
}
