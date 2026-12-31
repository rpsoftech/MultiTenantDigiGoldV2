package paging

import (
	"encoding/base64"
	"errors"
	"testing"
	"time"
)

func TestCursorRoundTripsAndRefusesTheRest(t *testing.T) {
	p := Position{At: time.Date(2026, 3, 4, 5, 6, 7, 123456000, time.UTC), UUID: "019a0000-0000-7000-8000-000000000001"}
	got, err := Parse(p.String())
	if err != nil || !got.At.Equal(p.At) || got.UUID != p.UUID {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	if got, err := Parse(""); err != nil || got != Start() {
		t.Fatalf("empty cursor: %+v %v", got, err)
	}
	enc := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	for _, bad := range []string{"1", "9223372036854775807", "not a cursor", enc("1|x"), enc("x|" + p.UUID), enc("-1|" + p.UUID),
		enc("9223372036854775807|" + p.UUID), enc("1" + p.UUID), enc("1|urn:uuid:" + p.UUID)} {
		if _, err := Parse(bad); !errors.Is(err, ErrCursor) {
			t.Errorf("cursor %q: %v", bad, err)
		}
	}
}

func TestDaysAreIndiaDaysBothIncluded(t *testing.T) {
	since, until, err := Days("2026-03-04", "2026-03-04")
	if err != nil {
		t.Fatal(err)
	}
	if want := time.Date(2026, 3, 3, 18, 30, 0, 0, time.UTC); !since.Equal(want) || !until.Equal(want.Add(24*time.Hour)) {
		t.Fatalf("range %s to %s", since, until)
	}
	for _, c := range [][2]string{{"2026-03-05", "2026-03-04"}, {"04-03-2026", ""}, {"", "soon"}, {"1969-01-01", ""}} {
		if _, _, err := Days(c[0], c[1]); !errors.Is(err, ErrDates) {
			t.Errorf("%v: %v", c, err)
		}
	}
	if since, until, err := Days("", ""); err != nil || !since.Before(time.Now()) || !until.After(time.Now()) {
		t.Fatalf("open range: %s %s %v", since, until, err)
	}
}

func TestCutGivesACursorOnlyWhenMoreRemains(t *testing.T) {
	at := func(n int) Position {
		return Position{At: time.UnixMicro(int64(n)), UUID: "019a0000-0000-7000-8000-000000000001"}
	}
	if page, next := Cut([]int{1, 2}, 2, at); len(page) != 2 || next != "" {
		t.Fatalf("last page: %v %q", page, next)
	}
	page, next := Cut([]int{1, 2, 3}, 2, at)
	if len(page) != 2 || next != at(2).String() {
		t.Fatalf("first page: %v %q", page, next)
	}
}
