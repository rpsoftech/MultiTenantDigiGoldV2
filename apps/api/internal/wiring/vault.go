package wiring

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sip"
)

// wireVault adds the customer's wallet reads and SIP routes. Reading needs only sign in. SIPs also need prices; with
// no SIP_PROVIDER a customer can still see, pause and cancel plans but cannot start one. The scheduler that debits
// them runs in the worker, never here.
func (c *Core) wireVault(deps *server.Deps, ev eventParts) error {
	if deps.Auth == nil {
		return nil
	}
	deps.Wallet = &ledger.Reader{DB: c.Pool}
	if deps.Pricing == nil {
		return nil
	}
	reg := sip.NewRegistry()
	switch c.Cfg.SIPProvider {
	case "":
		c.Log.Info("SIP_PROVIDER is not set: customers cannot start a SIP")
	case "fake":
		if c.Cfg.Env == "production" {
			return errors.New("SIP_PROVIDER=fake is not allowed when APP_ENV=production")
		}
		if err := reg.Register(&sip.Fake{}); err != nil {
			return err
		}
	default:
		return errors.New("SIP_PROVIDER is not supported")
	}
	plans, err := sip.New(c.Pool, deps.Pricing, reg, sip.MarketCalendar{Rates: pricing.RedisSource{Client: c.Redis}}, ev.Notifier, c.Log)
	if err != nil {
		return err
	}
	provider := c.Cfg.SIPProvider
	deps.Plans = func(v1 fiber.Router, a *auth.Service) { sip.Routes(v1, plans, provider, a) }
	return nil
}
