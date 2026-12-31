// Package sip runs systematic investment plans: a customer buys a fixed amount of gold or silver on a schedule.
//
// Rules this package keeps:
//   - A SIP debits on weekdays only (Monday to Friday, India time). A monthly SIP whose day falls on a weekend moves
//     to the following Monday.
//   - Every debit is one row in sip_runs, unique per SIP and scheduled time. Planning a run and moving the SIP to
//     its next time is one transaction, so a scheduler that runs twice, or on two machines, plans each debit once.
//   - The server prices every debit again through the pricing engine, locks a quote, collects the money through a
//     provider and writes one ledger entry under an idempotency key derived from the run. Nothing external is
//     called inside a database transaction.
//   - A reminder goes out before each debit, and every outcome that matters to the customer raises an event.
//   - Three failed debits in a row cancel the SIP. A skipped debit (holiday, no usable rate) is not a failure.
package sip

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Frequencies, matching sip_freq_t.
const (
	Daily   = "daily"
	Weekly  = "weekly"
	Monthly = "monthly"
)

// IST is India time, the clock every schedule runs on.
var IST = func() *time.Location {
	loc, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		return time.FixedZone("IST", 5*3600+1800)
	}
	return loc
}()

// ErrBadSchedule is returned for a schedule that cannot be run.
var ErrBadSchedule = errors.New("sip: invalid schedule")

// Schedule says when a SIP debits. The zero DayOfWeek and DayOfMonth mean "not used".
type Schedule struct {
	Frequency  string
	RunTime    string // HH:MM, India time
	DayOfWeek  int    // 1 Monday to 5 Friday, weekly only
	DayOfMonth int    // 1 to 28, monthly only
}

// Validate checks the shape of the schedule.
func (s Schedule) Validate() error {
	if _, _, err := parseClock(s.RunTime); err != nil {
		return err
	}
	switch s.Frequency {
	case Daily:
		if s.DayOfWeek != 0 || s.DayOfMonth != 0 {
			return fmt.Errorf("%w: a daily schedule has no day", ErrBadSchedule)
		}
	case Weekly:
		if s.DayOfWeek < 1 || s.DayOfWeek > 5 || s.DayOfMonth != 0 {
			return fmt.Errorf("%w: a weekly schedule needs a weekday from 1 (Monday) to 5 (Friday)", ErrBadSchedule)
		}
	case Monthly:
		if s.DayOfMonth < 1 || s.DayOfMonth > 28 || s.DayOfWeek != 0 {
			return fmt.Errorf("%w: a monthly schedule needs a day of the month from 1 to 28", ErrBadSchedule)
		}
	default:
		return fmt.Errorf("%w: frequency", ErrBadSchedule)
	}
	return nil
}

func parseClock(s string) (h, m int, err error) {
	hs, ms, ok := strings.Cut(s, ":")
	if !ok || len(hs) != 2 || len(ms) != 2 {
		return 0, 0, fmt.Errorf("%w: run_time must be HH:MM", ErrBadSchedule)
	}
	h, err1 := strconv.Atoi(hs)
	m, err2 := strconv.Atoi(ms)
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("%w: run_time must be HH:MM", ErrBadSchedule)
	}
	return h, m, nil
}

// IsWeekday reports whether t falls on Monday to Friday in India.
func IsWeekday(t time.Time) bool {
	d := t.In(IST).Weekday()
	return d != time.Saturday && d != time.Sunday
}

// NextRun returns the first debit time strictly after the given instant. The schedule must be valid.
func NextRun(s Schedule, after time.Time) (time.Time, error) {
	if err := s.Validate(); err != nil {
		return time.Time{}, err
	}
	h, m, _ := parseClock(s.RunTime)
	at := func(y int, mo time.Month, d int) time.Time { return time.Date(y, mo, d, h, m, 0, 0, IST) }
	a := after.In(IST)

	switch s.Frequency {
	case Daily:
		for i := 0; i < 8; i++ {
			c := at(a.Year(), a.Month(), a.Day()+i)
			if IsWeekday(c) && c.After(after) {
				return c.UTC(), nil
			}
		}
	case Weekly:
		for i := 0; i < 8; i++ {
			c := at(a.Year(), a.Month(), a.Day()+i)
			if int(c.Weekday()) == s.DayOfWeek && c.After(after) {
				return c.UTC(), nil
			}
		}
	case Monthly:
		// The month before is tried too: its occurrence can move across the month end and still lie ahead.
		for i := -1; i < 3; i++ {
			c := at(a.Year(), a.Month()+time.Month(i), s.DayOfMonth)
			for !IsWeekday(c) {
				c = at(c.Year(), c.Month(), c.Day()+1) // a weekend day moves to Monday
			}
			if c.After(after) {
				return c.UTC(), nil
			}
		}
	}
	return time.Time{}, fmt.Errorf("%w: no next run", ErrBadSchedule)
}
