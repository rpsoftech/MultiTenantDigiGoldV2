package wiring

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/kyc"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
)

// wireKYC adds the KYC routes when KYC_PROVIDER is set. Verification results reach the customer through the same
// notification events as receipts, so it needs the event parts and sign in.
func wireKYC(deps *server.Deps, cfg config.Config, pool *db.Pool, ev eventParts, log *slog.Logger) error {
	if cfg.KYC.Provider == "" || deps.Auth == nil {
		return nil
	}
	reg := kyc.NewRegistry()
	switch cfg.KYC.Provider {
	case kyc.SetuName:
		s, err := kyc.NewSetu(kyc.SetuConfig{BaseURL: cfg.KYC.SetuBaseURL, ClientID: cfg.KYC.SetuClientID,
			ClientSecret: cfg.KYC.SetuClientSecret, ProductInstanceID: cfg.KYC.SetuProductInstanceID})
		if err != nil {
			return fmt.Errorf("SETU_*: %w", err)
		}
		if err := reg.Register(s); err != nil {
			return err
		}
	case "fake":
		if cfg.Env == "production" {
			return errors.New("KYC_PROVIDER=fake is not allowed when APP_ENV=production")
		}
		log.Warn("KYC_PROVIDER=fake: every PAN is verified, for local and staging use only")
		if err := reg.Register(&kyc.Fake{}); err != nil {
			return err
		}
	default:
		return fmt.Errorf("KYC_PROVIDER %q is not supported", cfg.KYC.Provider)
	}
	svc, err := kyc.New(pool, reg, cfg.KYC.Provider, ev.Notifier, log)
	if err != nil {
		return err
	}
	deps.KYC = svc
	return nil
}
