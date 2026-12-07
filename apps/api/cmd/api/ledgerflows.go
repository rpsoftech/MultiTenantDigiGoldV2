package main

import (
	"errors"
	"log/slog"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/counter"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/otpdelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/withdrawal"
)

// wireLedgerFlows adds counter credits and withdrawals to deps. They need sign in and prices, so without both they
// are left out. Notifications and receipts are not built yet: the log sender stands in, and like the code sender
// for sign in it is refused in production. One time codes reach the sender through events (otp), receipts directly.
func wireLedgerFlows(deps *server.Deps, cfg config.Config, pool *db.Pool, prices *pricing.Service, sender notify.Sender, otp *otpdelivery.Dispatcher, log *slog.Logger) error {
	if deps.Auth == nil || prices == nil {
		return nil
	}
	if cfg.OTPSender != "log" {
		return errors.New("counter credits and withdrawals need OTP_SENDER=log until the notification sender exists")
	}
	if cfg.Env == "production" {
		return errors.New("the log notification sender is not allowed when APP_ENV=production")
	}
	secret := []byte(cfg.AuthSecret)
	var err error
	if deps.Counter, err = counter.New(pool, prices, sender, otp, secret, log); err != nil {
		return err
	}
	deps.Withdrawal, err = withdrawal.New(pool, withdrawal.PricingRates{Svc: prices}, sender, otp, secret, log)
	return err
}
