package wiring

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
)

// newTenantConfig builds the per-tenant credential service, or returns nil when SECRETS_KEYS is not set: providers
// then use the environment settings only, as before. A malformed key list is a startup error, never a silent skip.
func newTenantConfig(cfg config.Config, pool *db.Pool, log *slog.Logger) (*tenantconfig.Service, error) {
	if cfg.Secrets.Keys == "" {
		log.Info("SECRETS_KEYS is not set: providers use the environment settings, tenants cannot store their own credentials")
		return nil, nil
	}
	keys, err := secretbox.ParseKeys(cfg.Secrets.Keys, cfg.Secrets.Active)
	if err != nil {
		return nil, fmt.Errorf("SECRETS_KEYS: %w", err)
	}
	return &tenantconfig.Service{Pool: pool, Keys: keys, Default: tenancy.PGStore{Pool: pool}, Log: log}, nil
}

// notifyConfigSource lets the notification providers read their credentials through the resolver. The channel decides
// the kind; a tenant with no configuration (and no platform default one) is "not found", so the environment provider
// carries the message.
type notifyConfigSource struct{ svc *tenantconfig.Service }

func (s notifyConfigSource) TenantConfig(ctx context.Context, ch notify.Channel) (notify.TenantConfig, bool, error) {
	var kind tenantconfig.Kind
	switch ch {
	case notify.ChannelWhatsApp:
		kind = tenantconfig.KindWhatsApp
	case notify.ChannelEmail:
		kind = tenantconfig.KindEmail
	default:
		return notify.TenantConfig{}, false, nil
	}
	r, err := s.svc.Resolve(ctx, kind)
	switch {
	case err == nil:
		return notify.TenantConfig{Provider: r.Provider, Fields: r.Creds, Shared: r.Fallback,
			Key: fmt.Sprintf("%d/%s/%d", r.SourceTenantID, r.Kind, r.Version)}, true, nil
	case errors.Is(err, tenantconfig.ErrNotConfigured), errors.Is(err, db.ErrNoTenant):
		return notify.TenantConfig{}, false, nil
	}
	return notify.TenantConfig{}, false, err
}

// notifySource returns the config source for the notification providers, nil when per-tenant credentials are off.
func notifySource(svc *tenantconfig.Service) notify.ConfigSource {
	if svc == nil {
		return nil
	}
	return notifyConfigSource{svc}
}
