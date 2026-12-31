package withdrawal

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateKeepsWholeCharacters(t *testing.T) {
	if got := truncate("abc", 5); got != "abc" {
		t.Fatalf("short: %q", got)
	}
	if got := truncate("abcdef", 3); got != "abc" {
		t.Fatalf("ascii: %q", got)
	}
	// "é" is two bytes, "₹" three, "🪙" four. A cut inside any of them must back up to the previous character.
	for _, in := range []string{strings.Repeat("é", 200), strings.Repeat("₹", 200), strings.Repeat("🪙", 200), "a" + strings.Repeat("🪙", 100)} {
		for n := 0; n <= 20; n++ {
			got := truncate(in, n)
			if len(got) > n || !utf8.ValidString(got) || !strings.HasPrefix(in, got) {
				t.Fatalf("truncate(%q, %d) = %q", in[:12], n, got)
			}
		}
	}
	if got := truncate("🪙🪙", 5); got != "🪙" {
		t.Fatalf("got %q", got)
	}
	for _, n := range []int{0, -1, -100} {
		if got := truncate("abc", n); got != "" {
			t.Fatalf("truncate(abc, %d) = %q", n, got)
		}
	}
	if truncate("é", 1) != "" {
		t.Fatal("cut inside the only character must give an empty string")
	}
}
