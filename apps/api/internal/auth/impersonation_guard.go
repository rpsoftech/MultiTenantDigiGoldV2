package auth

import (
	"context"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

// RefuseImpersonation answers 403 to a platform user acting as a shop. It goes on every route that makes or changes
// something that keeps working after the impersonation ends: keys, webhooks, provider credentials, fraud limits. Use it after
// RequireAuth.
func RefuseImpersonation(c fiber.Ctx) error { return ownAccountOnly(c) }

// CheckNotImpersonating returns ErrForbidden for a context that acts for a shop by impersonation. The services behind
// the guarded routes call it too, so a caller that does not come through those routes is refused as well.
func CheckNotImpersonating(ctx context.Context) error {
	if o, ok := db.OperatorFrom(ctx); ok && o.Kind == db.OperatorImpersonation {
		return ErrForbidden
	}
	return nil
}
