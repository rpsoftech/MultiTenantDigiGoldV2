package webhooks

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestCheckURL(t *testing.T) {
	for _, ok := range []string{"https://hooks.example.com/in", "https://erp.shop.in:8443/webhooks/digigold", "https://8.8.8.8/x"} {
		if err := CheckURL(ok); err != nil {
			t.Errorf("%s refused: %v", ok, err)
		}
	}
	for name, bad := range map[string]string{
		"http":             "http://hooks.example.com/in",
		"localhost":        "https://localhost/in",
		"localhost dot":    "https://localhost./in",
		"sub localhost":    "https://a.localhost/in",
		"loopback ip":      "https://127.0.0.1/in",
		"loopback ipv6":    "https://[::1]/in",
		"private 10":       "https://10.0.0.5/in",
		"private 192":      "https://192.168.1.1/in",
		"metadata":         "https://169.254.169.254/latest/meta-data",
		"unspecified":      "https://0.0.0.0/in",
		"internal suffix":  "https://db.internal/in",
		"local suffix":     "https://printer.local/in",
		"single label":     "https://intranet/in",
		"credentials":      "https://user:pass@hooks.example.com/in",
		"query string":     "https://hooks.example.com/in?token=abc",
		"empty query mark": "https://hooks.example.com/in?",
		"fragment":         "https://hooks.example.com/in#x",
		"not a url":        "::::",
		"empty":            "",
		"ftp":              "ftp://hooks.example.com/in",
		"scheme less":      "hooks.example.com/in",
	} {
		if err := CheckURL(bad); err == nil {
			t.Errorf("%s: %q accepted", name, bad)
		}
	}
}

func TestPublicAddress(t *testing.T) {
	for _, ip := range []string{"8.8.8.8", "1.1.1.1", "2606:4700:4700::1111"} {
		if !publicAddress(netip.MustParseAddr(ip)) {
			t.Errorf("%s should be public", ip)
		}
	}
	for _, ip := range []string{"127.0.0.1", "::1", "10.1.2.3", "172.16.0.1", "192.168.0.1", "169.254.169.254", "0.0.0.0", "::",
		"224.0.0.1", "ff02::1", "100.64.0.1", "198.18.0.1", "240.0.0.1", "fc00::1", "fe80::1", "::ffff:127.0.0.1", "::ffff:10.0.0.1"} {
		if publicAddress(netip.MustParseAddr(ip)) {
			t.Errorf("%s should be blocked", ip)
		}
	}
}

func TestClientRefusesToDialInside(t *testing.T) {
	hit := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit <- struct{}{} }))
	defer srv.Close()
	_, err := NewClient(2*time.Second).Post(srv.URL, "application/json", nil) // 127.0.0.1
	if !errors.Is(err, ErrBlockedAddress) {
		t.Fatalf("dial to loopback: %v, want ErrBlockedAddress", err)
	}
	if classify(err) != errBlockedAddress {
		t.Fatalf("classify = %s", classify(err))
	}
	select {
	case <-hit:
		t.Fatal("the request reached the server")
	default:
	}
}

func TestClassify(t *testing.T) {
	// A deadline already in the past ends the context before this returns. With a short timeout and a sleep, a loaded
	// machine had not always fired the timer yet.
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if got := classify(ctx.Err()); got != errTimeout {
		t.Errorf("deadline = %s", got)
	}
	if got := classify(errors.New("boom")); got != errNetwork {
		t.Errorf("other = %s", got)
	}
}
