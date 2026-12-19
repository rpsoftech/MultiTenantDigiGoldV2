package apikeys

import (
	"context"
	"errors"
	"log/slog"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

type principalKey struct{}

// PrincipalFrom returns the key holder stored by RequireKey.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// RequireKey is middleware for routes served to a tenant's own systems. The key arrives as "Authorization: Bearer
// <key>" (or X-API-Key). The tenant is found from the key, not from the host, so these routes sit outside the
// host based tenant middleware. It stores the principal, the tenant and the actor of the change log in the context.
// Use RequireScope after it.
func (s *Service) RequireKey(log *slog.Logger) fiber.Handler {
	return func(c fiber.Ctx) error {
		plain := presentedKey(c)
		if plain == "" {
			return unauthorized(c)
		}
		p, err := s.Authenticate(c.Context(), plain, c.Method())
		switch {
		case err == nil:
		case errors.Is(err, ErrUnauthorized):
			return unauthorized(c)
		case errors.Is(err, tenancy.ErrSuspended):
			return httpx.Error(c, fiber.StatusForbidden, "tenant_suspended", "this shop is suspended")
		case errors.Is(err, tenancy.ErrLapsed):
			return httpx.Error(c, fiber.StatusForbidden, "tenant_lapsed", "this shop is read only")
		default:
			return txhttp.Internal(c, log, err)
		}
		ctx := context.WithValue(c.Context(), principalKey{}, p)
		ctx = db.WithTenantID(ctx, p.TenantID)
		ctx = tenancy.NewContext(ctx, tenancy.Tenant{ID: p.TenantID, UUID: p.TenantUUID, Status: tenancy.StatusActive})
		// The change log records the key as the author of what it writes.
		ctx = db.WithActor(ctx, db.Actor{Kind: db.ActorSystem, Ref: "api_key:" + p.KeyUUID})
		c.SetContext(ctx)
		return c.Next()
	}
}

// RequireScope allows a key that holds every one of the scopes. Use it after RequireKey.
func RequireScope(scopes ...string) fiber.Handler {
	return func(c fiber.Ctx) error {
		p, ok := PrincipalFrom(c.Context())
		if !ok {
			return unauthorized(c)
		}
		for _, sc := range scopes {
			if !p.has(sc) {
				return httpx.Error(c, fiber.StatusForbidden, "insufficient_scope", "this key lacks the scope "+sc)
			}
		}
		return c.Next()
	}
}

func presentedKey(c fiber.Ctx) string {
	h := c.Get("Authorization")
	const prefix = "Bearer "
	if len(h) > len(prefix) && strings.EqualFold(h[:len(prefix)], prefix) {
		return strings.TrimSpace(h[len(prefix):])
	}
	return strings.TrimSpace(c.Get("X-API-Key"))
}

func unauthorized(c fiber.Ctx) error {
	c.Set("WWW-Authenticate", "Bearer")
	return httpx.Error(c, fiber.StatusUnauthorized, "unauthorized", "a valid API key is required")
}
