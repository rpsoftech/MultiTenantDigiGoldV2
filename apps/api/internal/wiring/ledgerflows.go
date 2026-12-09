package wiring

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/counter"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/withdrawal"
)

// wireLedgerFlows adds counter credits and withdrawals to deps. They need sign in and prices, so without both they
// are left out. One time codes and receipts both reach the customer through events: the request only saves the event
// and the consumer sends it through the configured providers.
func wireLedgerFlows(deps *server.Deps, cfg config.Config, pool *db.Pool, prices *pricing.Service, ev eventParts, log *slog.Logger) error {
	if deps.Auth == nil || prices == nil {
		return nil
	}
	switch cfg.OTPSender {
	case "log":
		if cfg.Env == "production" {
			return errors.New("the log notification sender is not allowed when APP_ENV=production")
		}
	case "provider":
	default:
		return fmt.Errorf("counter credits and withdrawals need OTP_SENDER=log or provider, not %q", cfg.OTPSender)
	}
	otp := ev.Dispatcher
	secret := []byte(cfg.AuthSecret)
	var err error
	if deps.Counter, err = counter.New(pool, prices, ev.Notifier, otp, secret, log); err != nil {
		return err
	}
	deps.Withdrawal, err = withdrawal.New(pool, withdrawal.PricingRates{Svc: prices}, ev.Notifier, otp, secret, log)
	return err
}
