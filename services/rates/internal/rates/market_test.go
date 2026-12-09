package rates

import (
	"testing"
	"time"
)

func ist(t *testing.T, s string) time.Time {
	t.Helper()
	cal := DefaultCalendar()
	v, err := time.ParseInLocation("2006-01-02 15:04", s, cal.Loc)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func TestCalendarStatus(t *testing.T) {
	cal := DefaultCalendar()
	cal.Holidays = map[string]bool{}
	cases := []struct {
		name   string
		at     string
		extra  map[string]bool
		open   bool
		reason string
		next   string
	}{
		{"monday midday", "2026-12-07 12:00", nil, true, "open", ""},
		{"opens at nine sharp", "2026-12-07 09:00", nil, true, "open", ""},
		{"before open", "2026-12-07 08:59", nil, false, "after_hours", "2026-12-07 09:00"},
		{"closes at half past eleven", "2026-12-07 23:30", nil, false, "after_hours", "2026-12-08 09:00"},
		{"friday night rolls to monday", "2026-12-11 23:45", nil, false, "after_hours", "2026-12-14 09:00"},
		{"saturday", "2026-12-12 12:00", nil, false, "weekend", "2026-12-14 09:00"},
		{"sunday", "2026-12-13 12:00", nil, false, "weekend", "2026-12-14 09:00"},
		{"static holiday", "2026-08-14 12:00", map[string]bool{"2026-08-14": true}, false, "holiday", "2026-08-17 09:00"},
		{"runtime holiday", "2026-12-09 12:00", map[string]bool{"2026-12-09": true}, false, "holiday", "2026-12-10 09:00"},
		{"holiday then weekend skips both", "2026-12-11 12:00", map[string]bool{"2026-12-11": true}, false, "holiday", "2026-12-14 09:00"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := cal.Status(ist(t, c.at), c.extra)
			if m.Open != c.open || m.Reason != c.reason {
				t.Fatalf("got open=%v reason=%s want open=%v reason=%s", m.Open, m.Reason, c.open, c.reason)
			}
			if c.next == "" {
				if m.NextOpen != nil {
					t.Fatalf("open market has next_open %v", m.NextOpen)
				}
				return
			}
			if m.NextOpen == nil || !m.NextOpen.Equal(ist(t, c.next)) {
				t.Fatalf("next_open = %v, want %s", m.NextOpen, c.next)
			}
		})
	}
}

func TestStaticHolidayClosesMarket(t *testing.T) {
	cal := DefaultCalendar()
	h, err := ParseHolidays(" 2026-12-09 , 2026-12-25,")
	if err != nil {
		t.Fatal(err)
	}
	cal.Holidays = h
	if m := cal.Status(ist(t, "2026-12-09 12:00"), nil); m.Open || m.Reason != "holiday" {
		t.Fatalf("got %+v", m)
	}
	if m := cal.Status(ist(t, "2026-12-10 12:00"), nil); !m.Open {
		t.Fatalf("day after holiday should be open: %+v", m)
	}
}

func TestParseHolidays(t *testing.T) {
	if _, err := ParseHolidays("2026-13-45"); err == nil {
		t.Fatal("bad date accepted")
	}
	if got, err := ParseHolidays(""); err != nil || len(got) != 0 {
		t.Fatalf("empty: %v %v", got, err)
	}
}
