package wiring

import (
	"log/slog"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notifydelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
)

// paymentGateways is the registry of payment providers a tenant can configure. Razorpay is the first.
func paymentGateways() (*gateway.Registry, error) {
	reg := gateway.NewRegistry()
	if err := reg.Register(&gateway.Razorpay{}); err != nil {
		return nil, err
	}
	return reg, nil
}

// wirePurchase adds the online purchase routes. It needs sign in, prices and the per-tenant credential service
// (SECRETS_KEYS): a tenant pays through its own gateway account, so with no credential service there is nothing to
// pay through and the routes are left out. The quote routes need only sign in and prices, so they are set up first.
func wirePurchase(deps *server.Deps, pool *db.Pool, prices *pricing.Service, tc *tenantconfig.Service, ev eventParts, log *slog.Logger) error {
	if deps.Auth != nil {
		deps.Customer = signedInCustomer
	}
	if deps.Auth == nil || prices == nil || tc == nil {
		return nil
	}
	reg, err := paymentGateways()
	if err != nil {
		return err
	}
	deps.Purchase, err = purchase.New(pool, prices, tc, reg, ev.Notifier, log)
	return err
}

// registerPurchaseRefunds adds the refund handler to the worker's consumer. The handler calls the gateway, so it
// lives in the worker. Without the credential service no tenant can have a payment, so there is nothing to refund.
func registerPurchaseRefunds(consumer *events.Consumer, pool *db.Pool, tc *tenantconfig.Service, notifier *notifydelivery.Notifier, log *slog.Logger) error {
	if tc == nil {
		return nil
	}
	reg, err := paymentGateways()
	if err != nil {
		return err
	}
	purchase.Register(consumer, &purchase.Service{DB: pool, Creds: tc, Gateways: reg, Notify: notifier, Log: log})
	return nil
}
