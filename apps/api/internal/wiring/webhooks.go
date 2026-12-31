package wiring

import (
	"fmt"
	"log/slog"

	"github.com/redis/go-redis/v9"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/webhooks"
)

// newWebhooks builds the webhook service for the API (which manages endpoints and queues re-sends) and for the worker
// (which fans failure notices out and sends deliveries). The signing secrets are sealed with the same master keys as
// the provider credentials (SECRETS_KEYS). Without them endpoints cannot be created and the service answers 503 to
// that call; sending needs no new secret and works for endpoints that exist.
func newWebhooks(cfg config.Config, pool *db.Pool, rc *redis.Client, log *slog.Logger) (*webhooks.Service, error) {
	var keys *secretbox.Keyring
	if cfg.Secrets.Keys != "" {
		var err error
		if keys, err = secretbox.ParseKeys(cfg.Secrets.Keys, cfg.Secrets.Active); err != nil {
			return nil, fmt.Errorf("SECRETS_KEYS: %w", err)
		}
	}
	svc := &webhooks.Service{Pool: pool, Keys: keys, Tenants: tenancy.PGStore{Pool: pool}, Log: log}
	if rc != nil {
		svc.Bus = &events.Bus{Queue: queueFor(rc, cfg.EventsPrefix), Log: log}
	}
	return svc, nil
}
