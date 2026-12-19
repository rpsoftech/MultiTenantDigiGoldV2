package purchase

import "testing"

func TestMovedTooFar(t *testing.T) {
	cases := []struct {
		displayed, server, limit int64
		want                     bool
	}{
		{600_000, 600_000, 50, false},
		{603_000, 600_000, 50, false}, // exactly 0.5%
		{603_001, 600_000, 50, true},
		{597_000, 600_000, 50, false},
		{596_999, 600_000, 50, true},
		{1, 600_000, 50, true},
		{600_000, 600_000, 1, false},
		{600_061, 600_000, 1, true},
	}
	for _, c := range cases {
		if got := movedTooFar(c.displayed, c.server, c.limit); got != c.want {
			t.Errorf("displayed %d server %d limit %d: %v, want %v", c.displayed, c.server, c.limit, got, c.want)
		}
	}
}
