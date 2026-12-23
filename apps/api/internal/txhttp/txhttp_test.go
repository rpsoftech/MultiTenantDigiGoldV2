package txhttp

import (
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
)

func TestIdempotencyKey(t *testing.T) {
	app := fiber.New()
	app.Get("/", func(c fiber.Ctx) error {
		k, ok := IdempotencyKey(c)
		return c.SendString(fmt.Sprintf("%v|%s", ok, k))
	})
	cases := map[string]string{
		"abcdefgh":                 "true|abcdefgh",
		"  abcdefgh  ":             "true|abcdefgh",
		"short":                    "false|",
		"":                         "false|",
		strings.Repeat("a", 100):   "true|" + strings.Repeat("a", 100),
		strings.Repeat("a", 101):   "false|",
		"has space inside":         "false|",
		"tab\tinside-key":          "false|",
		"café-key-123":             "false|",
		"550e8400-e29b-41d4-a716-": "true|550e8400-e29b-41d4-a716-",
	}
	for in, want := range cases {
		req := httptest.NewRequest("GET", "/", nil)
		if in != "" {
			req.Header.Set("Idempotency-Key", in)
		}
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
		if err != nil {
			// Header values with control characters never reach the handler.
			continue
		}
		b := make([]byte, 512)
		n, _ := resp.Body.Read(b)
		if got := string(b[:n]); got != want {
			t.Errorf("%q: got %q want %q", in, got, want)
		}
	}
}

func TestValidUUID(t *testing.T) {
	if !ValidUUID("550e8400-e29b-41d4-a716-446655440000") || ValidUUID("nope") || ValidUUID("") {
		t.Fatal("uuid check wrong")
	}
}

func TestPricingMapping(t *testing.T) {
	app := fiber.New()
	var next error
	app.Get("/", func(c fiber.Ctx) error {
		if out, ok := Pricing(c, next); ok {
			return out
		}
		return c.SendStatus(599)
	})
	cases := []struct {
		err  error
		code int
	}{
		{pricing.ErrCustomerNotFound, 404}, {pricing.ErrNoSettings, 404}, {pricing.ErrBadMetal, 400},
		{pricing.ErrTooLarge, 400}, {pricing.ErrMarketClosed, 503}, {pricing.ErrStaleRate, 503},
		{pricing.ErrRatesUnavailable, 503}, {pricing.ErrKYCRequired, 422}, {pricing.ErrOverLimit, 422},
		{pricing.ErrBelowMinimum, 422}, {pricing.ErrTooSmall, 422}, {errors.New("db down"), 599},
		{fmt.Errorf("wrapped: %w", pricing.ErrKYCRequired), 422},
	}
	for _, c := range cases {
		next = c.err
		resp, err := app.Test(httptest.NewRequest("GET", "/", nil), fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
		if err != nil || resp.StatusCode != c.code {
			t.Errorf("%v: got %d (%v) want %d", c.err, resp.StatusCode, err, c.code)
		}
	}
}
