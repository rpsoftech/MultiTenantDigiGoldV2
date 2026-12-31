package sip

import (
	"testing"
	"time"
)

func ist(y int, mo time.Month, d, h, m int) time.Time { return time.Date(y, mo, d, h, m, 0, 0, IST) }

func TestNextRun(t *testing.T) {
	// 2026-12-07 is a Monday.
	cases := []struct {
		name  string
		s     Schedule
		after time.Time
		want  time.Time
	}{
		{"daily same day later", Schedule{Frequency: Daily, RunTime: "10:00"}, ist(2026, 12, 7, 9, 0), ist(2026, 12, 7, 10, 0)},
		{"daily same day passed", Schedule{Frequency: Daily, RunTime: "10:00"}, ist(2026, 12, 7, 10, 0), ist(2026, 12, 8, 10, 0)},
		{"daily skips saturday and sunday", Schedule{Frequency: Daily, RunTime: "10:00"}, ist(2026, 12, 11, 10, 0), ist(2026, 12, 14, 10, 0)},
		{"daily from a saturday", Schedule{Frequency: Daily, RunTime: "10:00"}, ist(2026, 12, 12, 6, 0), ist(2026, 12, 14, 10, 0)},
		{"daily from a sunday night", Schedule{Frequency: Daily, RunTime: "10:00"}, ist(2026, 12, 13, 23, 59), ist(2026, 12, 14, 10, 0)},
		{"weekly friday", Schedule{Frequency: Weekly, RunTime: "11:30", DayOfWeek: 5}, ist(2026, 12, 7, 0, 0), ist(2026, 12, 11, 11, 30)},
		{"weekly monday after its time", Schedule{Frequency: Weekly, RunTime: "11:30", DayOfWeek: 1}, ist(2026, 12, 7, 11, 30), ist(2026, 12, 14, 11, 30)},
		{"monthly day 15", Schedule{Frequency: Monthly, RunTime: "10:00", DayOfMonth: 15}, ist(2026, 12, 7, 0, 0), ist(2026, 12, 15, 10, 0)},
		{"monthly next month", Schedule{Frequency: Monthly, RunTime: "10:00", DayOfMonth: 5}, ist(2026, 12, 7, 10, 0), ist(2027, 1, 5, 10, 0)},
		// 2026-12-05 is a Saturday: the debit moves to Monday the 7th.
		{"monthly on a saturday moves to monday", Schedule{Frequency: Monthly, RunTime: "10:00", DayOfMonth: 5}, ist(2026, 11, 30, 0, 0), ist(2026, 12, 7, 10, 0)},
		// 2026-11-01 is a Sunday: the debit moves to Monday the 2nd.
		{"monthly on a sunday moves to monday", Schedule{Frequency: Monthly, RunTime: "10:00", DayOfMonth: 1}, ist(2026, 10, 5, 0, 0), ist(2026, 11, 2, 10, 0)},
		// 2027-02-28 is a Sunday: February's debit lands on Monday 1 March.
		{"monthly day 28 crosses the month end", Schedule{Frequency: Monthly, RunTime: "10:00", DayOfMonth: 28}, ist(2027, 2, 1, 0, 0), ist(2027, 3, 1, 10, 0)},
		{"monthly after a moved run goes to the next month", Schedule{Frequency: Monthly, RunTime: "10:00", DayOfMonth: 28}, ist(2027, 3, 1, 10, 0), ist(2027, 3, 29, 10, 0)},
		{"monthly december to january", Schedule{Frequency: Monthly, RunTime: "10:00", DayOfMonth: 20}, ist(2026, 12, 21, 10, 0), ist(2027, 1, 20, 10, 0)},
	}
	for _, c := range cases {
		got, err := NextRun(c.s, c.after)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !got.Equal(c.want) {
			t.Errorf("%s: got %s want %s", c.name, got.In(IST), c.want)
		}
		if !IsWeekday(got) {
			t.Errorf("%s: %s is not a weekday", c.name, got.In(IST))
		}
	}
}

// Whatever the schedule, the next run is later than the instant given and never on a weekend, for two years of days.
func TestNextRunAlwaysWeekdayAndAhead(t *testing.T) {
	schedules := []Schedule{{Frequency: Daily, RunTime: "00:00"}, {Frequency: Daily, RunTime: "23:59"}}
	for d := 1; d <= 5; d++ {
		schedules = append(schedules, Schedule{Frequency: Weekly, RunTime: "09:15", DayOfWeek: d})
	}
	for d := 1; d <= 28; d++ {
		schedules = append(schedules, Schedule{Frequency: Monthly, RunTime: "09:15", DayOfMonth: d})
	}
	start := ist(2026, 1, 1, 0, 0)
	for _, s := range schedules {
		for h := 0; h < 24*365*2; h += 7 {
			after := start.Add(time.Duration(h) * time.Hour)
			got, err := NextRun(s, after)
			if err != nil {
				t.Fatalf("%+v after %s: %v", s, after, err)
			}
			if !got.After(after) || !IsWeekday(got) {
				t.Fatalf("%+v after %s: got %s", s, after, got.In(IST))
			}
		}
	}
}

// Walking a schedule from one run to the next never repeats and never goes back.
func TestNextRunChainIsStrictlyIncreasing(t *testing.T) {
	for _, s := range []Schedule{
		{Frequency: Daily, RunTime: "10:00"}, {Frequency: Weekly, RunTime: "10:00", DayOfWeek: 3},
		{Frequency: Monthly, RunTime: "10:00", DayOfMonth: 28}, {Frequency: Monthly, RunTime: "10:00", DayOfMonth: 1},
	} {
		cur := ist(2026, 1, 1, 0, 0)
		for i := 0; i < 800; i++ {
			next, err := NextRun(s, cur)
			if err != nil {
				t.Fatal(err)
			}
			if !next.After(cur) {
				t.Fatalf("%+v step %d: %s then %s", s, i, cur, next)
			}
			cur = next
		}
	}
}

func TestScheduleValidate(t *testing.T) {
	bad := []Schedule{
		{Frequency: "hourly", RunTime: "10:00"},
		{Frequency: Daily, RunTime: "10:00", DayOfWeek: 1},
		{Frequency: Daily, RunTime: "10:00", DayOfMonth: 1},
		{Frequency: Weekly, RunTime: "10:00"},
		{Frequency: Weekly, RunTime: "10:00", DayOfWeek: 6}, // Saturday is not allowed
		{Frequency: Weekly, RunTime: "10:00", DayOfWeek: 0},
		{Frequency: Weekly, RunTime: "10:00", DayOfWeek: 1, DayOfMonth: 3},
		{Frequency: Monthly, RunTime: "10:00"},
		{Frequency: Monthly, RunTime: "10:00", DayOfMonth: 29},
		{Frequency: Monthly, RunTime: "10:00", DayOfMonth: 5, DayOfWeek: 2},
		{Frequency: Daily, RunTime: "24:00"},
		{Frequency: Daily, RunTime: "9:00"},
		{Frequency: Daily, RunTime: "10:60"},
		{Frequency: Daily, RunTime: ""},
	}
	for _, s := range bad {
		if err := s.Validate(); err == nil {
			t.Errorf("%+v accepted", s)
		}
		if _, err := NextRun(s, time.Now()); err == nil {
			t.Errorf("%+v ran", s)
		}
	}
	for _, s := range []Schedule{
		{Frequency: Daily, RunTime: "00:00"}, {Frequency: Weekly, RunTime: "23:59", DayOfWeek: 5},
		{Frequency: Monthly, RunTime: "12:00", DayOfMonth: 28},
	} {
		if err := s.Validate(); err != nil {
			t.Errorf("%+v: %v", s, err)
		}
	}
}
