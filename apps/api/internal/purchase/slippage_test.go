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

// The displayed rate is untrusted. A value near the top of int64 must not wrap the arithmetic into a pass.
func TestMovedTooFarCannotOverflow(t *testing.T) {
	const max = int64(^uint64(0) >> 1)
	cases := []struct {
		displayed, server, limit int64
	}{
		{max, 600_000, 50},
		{max, 1, 50},
		{max - 1, 600_000, 1},
		{0, 600_000, 50},
		{-max, 600_000, 50},
		{-1, 600_000, 50},
	}
	for _, c := range cases {
		if !movedTooFar(c.displayed, c.server, c.limit) {
			t.Errorf("displayed %d server %d limit %d passed the slippage check", c.displayed, c.server, c.limit)
		}
	}
	// A huge but honest server rate still compares exactly.
	if movedTooFar(max, max, 50) {
		t.Error("equal rates at int64 max were refused")
	}
}
