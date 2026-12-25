// Package paging holds what the shop's lists share: the opaque cursor of keyset pages, page sizes and IST date
// ranges. Lists are newest first and ordered by (time, public uuid), so a row that arrives while someone reads is
// above their cursor and no page repeats or skips the rows below it.
package paging

import (
	"encoding/base64"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Page sizes.
const (
	DefaultLimit = 25
	MaxLimit     = 100
)

var (
	// ErrCursor is a cursor that this server did not make, or that was changed.
	ErrCursor = errors.New("paging: cursor is not valid")
	// ErrDates is a date that is not YYYY-MM-DD, or a range that ends before it starts.
	ErrDates = errors.New("paging: dates must be YYYY-MM-DD, and to must not be before from")
)

// ist is India time: the dates staff pick are IST days.
var ist = time.FixedZone("IST", 5*3600+1800)

// far is later than any row.
var far = time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC)

// Position is a place in a list: a page holds the rows strictly after it, newest first. A query compares
// (created_at, uuid) < (At, UUID).
type Position struct {
	At   time.Time
	UUID string
}

// Start is the place before the newest row.
func Start() Position { return Position{At: far, UUID: "ffffffff-ffff-ffff-ffff-ffffffffffff"} }

// String writes the cursor. It names the last row of a page by time and public uuid, never by an internal id.
func (p Position) String() string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(p.At.UTC().UnixMicro(), 10) + "|" + p.UUID))
}

// Parse reads what String wrote. An empty cursor is the start of the list; anything else is ErrCursor.
func Parse(cursor string) (Position, error) {
	if cursor == "" {
		return Start(), nil
	}
	if len(cursor) > 200 {
		return Position{}, ErrCursor
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return Position{}, ErrCursor
	}
	micro, id, ok := strings.Cut(string(raw), "|")
	n, err := strconv.ParseInt(micro, 10, 64)
	if !ok || err != nil || n <= 0 || n >= far.UnixMicro() || len(id) != 36 {
		return Position{}, ErrCursor
	}
	if _, err := uuid.Parse(id); err != nil {
		return Position{}, ErrCursor
	}
	return Position{At: time.UnixMicro(n).UTC(), UUID: strings.ToLower(id)}, nil
}

// Limit is the page size for what a caller asked: DefaultLimit for nothing, never more than MaxLimit.
func Limit(n int) int {
	if n <= 0 {
		return DefaultLimit
	}
	return min(n, MaxLimit)
}

// Cut takes a page out of up to limit+1 rows. next is the cursor of the following page, empty at the end.
func Cut[T any](rows []T, limit int, at func(T) Position) (page []T, next string) {
	if len(rows) <= limit {
		return rows, ""
	}
	page = rows[:limit]
	return page, at(page[limit-1]).String()
}

// Days turns two IST dates, both included and both optional, into the time range [since, until).
func Days(from, to string) (since, until time.Time, err error) {
	since, until = time.Unix(0, 0).UTC(), far
	if from != "" {
		if since, err = day(from); err != nil {
			return since, until, err
		}
	}
	if to != "" {
		last, err := day(to)
		if err != nil || (from != "" && last.Before(since)) {
			return since, until, ErrDates
		}
		until = last.AddDate(0, 0, 1)
	}
	return since, until, nil
}

func day(s string) (time.Time, error) {
	t, err := time.ParseInLocation(time.DateOnly, s, ist)
	if err != nil || t.Year() < 1970 || t.Year() > 9000 {
		return time.Time{}, ErrDates
	}
	return t, nil
}
