package wiring

import (
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/support"
	"log/slog"
)

// wireSupport adds the support ticket routes for customers and tenant staff. Updates reach the customer through the
// same notification events as receipts, so it needs the event parts and sign in. The platform support routes
// (/platform/v1/support) stay off until the platform sign in provides deps.SupportPlatformAuth.
func wireSupport(deps *server.Deps, pool *db.Pool, ev eventParts, log *slog.Logger) error {
	if deps.Auth == nil {
		return nil
	}
	svc, err := support.New(pool, ev.Notifier, log)
	if err != nil {
		return err
	}
	deps.Support = svc
	return nil
}
