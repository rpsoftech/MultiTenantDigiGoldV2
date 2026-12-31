package tenancy

import (
	"errors"
	"strings"
	"testing"
)

func TestParseDomain(t *testing.T) {
	long := strings.Repeat("a", 63)
	for in, want := range map[string]string{
		"shop.example.com":      "shop.example.com",
		" Shop.Example.COM. ":   "shop.example.com",
		"shop.example.com:443":  "shop.example.com",
		"xn--9ckxb1d.in":        "xn--9ckxb1d.in",
		"a-1.shop.localhost":    "a-1.shop.localhost",
		long + ".example.com":   long + ".example.com",
		"shop.example.com:8080": "shop.example.com",
	} {
		if got, err := ParseDomain(in); err != nil || got != want {
			t.Errorf("ParseDomain(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "   ", "localhost", "https://shop.example.com", "shop.example.com/admin", "shop example.com", "*.example.com",
		"shop..example.com", ".example.com", "-shop.example.com", "shop-.example.com", "shop_a.example.com",
		"user@shop.example.com", "192.168.1.10", "::1", "[::1]:80", "दुकान.in", "a" + long + ".com",
		strings.Repeat(long+".", 4) + "com",
	} {
		if got, err := ParseDomain(in); !errors.Is(err, ErrInvalidDomain) {
			t.Errorf("ParseDomain(%q) = %q, %v; want ErrInvalidDomain", in, got, err)
		}
	}
}
