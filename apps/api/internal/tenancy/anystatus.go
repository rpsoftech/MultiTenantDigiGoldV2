package tenancy

import (
	"errors"
	"log/slog"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
)

// AnyStatus resolves the tenant like Middleware but lets every status through. It is only for signed messages from a
// provider about money a customer has already paid: a shop that lapsed or was suspended since must not lose them.
// The route that uses it must check the signature itself.
func AnyStatus(r *Resolver, log *slog.Logger) fiber.Handler {
	return func(c fiber.Ctx) error {
		t, err := r.Resolve(c.Context(), c.Hostname())
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return httpx.Error(c, fiber.StatusNotFound, "tenant_not_found", "unknown domain")
			}
			log.ErrorContext(c.Context(), "tenant resolve failed", "error", err)
			return httpx.Error(c, fiber.StatusServiceUnavailable, "tenant_unavailable", "try again shortly")
		}
		ctx := NewContext(c.Context(), t)
		ctx = db.WithTenantID(ctx, t.ID)
		c.SetContext(ctx)
		return c.Next()
	}
}
