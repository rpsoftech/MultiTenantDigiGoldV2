package recon

import (
	"reflect"
	"testing"
	"time"
)

func reflectFields(v any) []string {
	t := reflect.TypeOf(v)
	out := make([]string, 0, t.NumField())
	for i := 0; i < t.NumField(); i++ {
		out = append(out, t.Field(i).Name)
	}
	return out
}

func TestDayBoundsAreIndiaMidnightInUTC(t *testing.T) {
	d, err := ParseDay("2026-12-01")
	if err != nil {
		t.Fatal(err)
	}
	from, to := d.Bounds()
	if from != time.Date(2026, 11, 30, 18, 30, 0, 0, time.UTC) || to != time.Date(2026, 12, 1, 18, 30, 0, 0, time.UTC) {
		t.Fatalf("bounds %v %v", from, to)
	}
	if d.String() != "2026-12-01" || d.AddDays(-1).String() != "2026-11-30" || d.AddDays(31).String() != "2027-01-01" {
		t.Fatal("day arithmetic")
	}
	if _, err := ParseDay("2026-13-01"); err == nil {
		t.Fatal("bad date accepted")
	}
}

func TestDayOfUsesIST(t *testing.T) {
	// 18:29:59 UTC is 23:59:59 IST, still the 1st. One second later it is the 2nd in India.
	if got := DayOf(time.Date(2026, 12, 1, 18, 29, 59, 0, time.UTC)).String(); got != "2026-12-01" {
		t.Fatal(got)
	}
	if got := DayOf(time.Date(2026, 12, 1, 18, 30, 0, 0, time.UTC)).String(); got != "2026-12-02" {
		t.Fatal(got)
	}
	// 20:00 UTC on the 31st is already the 1st of the next month and year in India.
	if got := DayOf(time.Date(2026, 12, 31, 20, 0, 0, 0, time.UTC)).String(); got != "2027-01-01" {
		t.Fatal(got)
	}
}

func TestLastClosedDayWaitsForTheSettleDelay(t *testing.T) {
	s := &Service{}
	ist := func(h, m int) time.Time { return time.Date(2026, 12, 2, h, m, 0, 0, IST) }
	// Just before midnight IST on the 1st: the 1st is not over, the 30th is the newest closed day.
	if got := s.LastClosedDay(time.Date(2026, 12, 1, 23, 59, 59, 0, IST)); got.String() != "2026-11-30" {
		t.Fatalf("before midnight: %s", got)
	}
	// Midnight and the first hours of the 2nd: the 1st has ended but is still inside the settle delay (2h).
	if got := s.LastClosedDay(ist(0, 0)); got.String() != "2026-11-30" {
		t.Fatalf("at midnight: %s", got)
	}
	if got := s.LastClosedDay(ist(1, 59)); got.String() != "2026-11-30" {
		t.Fatalf("inside the delay: %s", got)
	}
	// From 02:00 IST the 1st is ready.
	if got := s.LastClosedDay(ist(2, 0)); got.String() != "2026-12-01" {
		t.Fatalf("after the delay: %s", got)
	}
	s.Delay = time.Hour
	if got := s.LastClosedDay(ist(1, 0)); got.String() != "2026-12-01" {
		t.Fatalf("custom delay: %s", got)
	}
}
