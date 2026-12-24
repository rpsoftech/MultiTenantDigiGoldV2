// Package txhttp holds the HTTP helpers shared by the counter credit and withdrawal handlers.
package txhttp

import (
	"errors"
	"log/slog"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
)

// Idempotency key limits.
const (
	MinKeyLen = 8
	MaxKeyLen = 100
)

// IdempotencyKey reads the Idempotency-Key header. It must be 8 to 100 printable ASCII characters.
func IdempotencyKey(c fiber.Ctx) (string, bool) {
	k := strings.TrimSpace(c.Get("Idempotency-Key"))
	if len(k) < MinKeyLen || len(k) > MaxKeyLen {
		return "", false
	}
	for i := 0; i < len(k); i++ {
		if k[i] < 0x21 || k[i] > 0x7e {
			return "", false
		}
	}
	return k, true
}

// MissingKey answers a request that has no usable Idempotency-Key header.
func MissingKey(c fiber.Ctx) error {
	return httpx.Error(c, fiber.StatusBadRequest, "idempotency_key_required",
		"send an Idempotency-Key header of 8 to 100 visible characters")
}

// ValidUUID reports whether s is a uuid.
func ValidUUID(s string) bool { _, err := uuid.Parse(s); return err == nil }

// NotFound answers 404.
func NotFound(c fiber.Ctx) error {
	return httpx.Error(c, fiber.StatusNotFound, "not_found", "not found")
}

// BadBody answers a body that cannot be read.
func BadBody(c fiber.Ctx) error {
	return httpx.Error(c, fiber.StatusBadRequest, "bad_body", "invalid request body")
}

// Internal logs and answers 500.
func Internal(c fiber.Ctx, log *slog.Logger, err error) error {
	log.ErrorContext(c.Context(), "request failed", "error", err, "path", c.Path())
	return httpx.Error(c, fiber.StatusInternalServerError, "internal", "internal error")
}

// Pricing maps a pricing engine error to an answer. It returns false when err is not one of them.
func Pricing(c fiber.Ctx, err error) (error, bool) {
	code := reason(err)
	switch {
	case errors.Is(err, pricing.ErrQuoteNotFound), errors.Is(err, pricing.ErrCustomerNotFound), errors.Is(err, pricing.ErrNoSettings):
		return httpx.Error(c, fiber.StatusNotFound, code, err.Error()), true
	case errors.Is(err, pricing.ErrBadMetal), errors.Is(err, pricing.ErrBadRequest), errors.Is(err, pricing.ErrTooLarge):
		return httpx.Error(c, fiber.StatusBadRequest, code, err.Error()), true
	case errors.Is(err, pricing.ErrMarketClosed), errors.Is(err, pricing.ErrStaleRate), errors.Is(err, pricing.ErrRatesUnavailable):
		return httpx.Error(c, fiber.StatusServiceUnavailable, code, "prices are paused right now"), true
	case pricing.IsClientError(err):
		return httpx.Error(c, fiber.StatusUnprocessableEntity, code, err.Error()), true
	}
	return nil, false
}

func reason(err error) string {
	for _, r := range []struct {
		err  error
		code string
	}{
		{pricing.ErrMarketClosed, "market_closed"}, {pricing.ErrStaleRate, "stale_rate"},
		{pricing.ErrRatesUnavailable, "rates_unavailable"}, {pricing.ErrBelowMinimum, "below_minimum"},
		{pricing.ErrKYCRequired, "kyc_required"}, {pricing.ErrOverLimit, "over_limit"},
		{pricing.ErrOverOrderLimit, "over_order_limit"},
		{pricing.ErrTooSmall, "too_small"}, {pricing.ErrTooLarge, "too_large"}, {pricing.ErrBadMetal, "bad_metal"},
		{pricing.ErrBadRequest, "bad_request"}, {pricing.ErrNoSettings, "not_configured"},
		{pricing.ErrQuoteNotFound, "quote_not_found"}, {pricing.ErrCustomerNotFound, "customer_not_found"},
	} {
		if errors.Is(err, r.err) {
			return r.code
		}
	}
	return "unavailable"
}
