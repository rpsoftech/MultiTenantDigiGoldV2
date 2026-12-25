package tenancy

import (
	"errors"
	"log/slog"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
)

// Middleware resolves the tenant from the request host, enforces its status and stores it in the request
// context together with the id that row-level security needs. Requests that cannot be tied to exactly one
// usable tenant stop here.
func Middleware(r *Resolver, log *slog.Logger) fiber.Handler {
	return func(c fiber.Ctx) error {
		t, err := r.Resolve(c.Context(), c.Hostname())
		if err != nil {
			if errors.Is(err, ErrNotFound) {
				return httpx.Error(c, fiber.StatusNotFound, "tenant_not_found", "unknown domain")
			}
			log.ErrorContext(c.Context(), "tenant resolve failed", "error", err)
			return httpx.Error(c, fiber.StatusServiceUnavailable, "tenant_unavailable", "try again shortly")
		}
		switch err := t.CheckRequest(c.Method(), c.Path(), time.Now()); {
		case errors.Is(err, ErrSuspended):
			return httpx.Error(c, fiber.StatusForbidden, "tenant_suspended", "this shop is suspended")
		case errors.Is(err, ErrLapsed):
			return httpx.Error(c, fiber.StatusForbidden, "tenant_lapsed", "this shop is read only")
		}
		ctx := NewContext(c.Context(), t)
		ctx = db.WithTenantID(ctx, t.ID)
		c.SetContext(ctx)
		return c.Next()
	}
}
