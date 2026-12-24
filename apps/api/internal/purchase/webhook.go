package purchase

import (
	"context"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/purchasedb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
)

// WebhookResult says what a verified webhook came to, for the answer and the log.
type WebhookResult string

const (
	WebhookApplied WebhookResult = "applied"
	WebhookIgnored WebhookResult = "ignored"
)

// HandleWebhook verifies and applies one gateway webhook for the tenant in ctx (the tenant comes from the request
// host). The signature is checked with the tenant's own webhook secret before anything is read from the body or
// written. Every way of failing the check (no payment configuration, another provider, no webhook secret, a
// signature made with another tenant's secret, a wrong signature) is the same ErrWebhookRejected, so the answer says
// nothing about which one it was.
//
// A verified event for an order this tenant does not know is acknowledged and logged, not retried: the signature
// proves the sender holds the tenant's secret, and the gateway account may carry other traffic.
func (s *Service) HandleWebhook(ctx context.Context, provider string, h http.Header, body []byte, ip string) (WebhookResult, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return "", ErrWebhookRejected
	}
	r, err := s.Creds.Resolve(ctx, tenantconfig.KindPayment)
	if err != nil {
		if !errors.Is(err, tenantconfig.ErrNotConfigured) {
			s.Log.ErrorContext(ctx, "webhook: resolve credentials failed", "tenant_id", tenantID, "error", err)
		}
		return "", ErrWebhookRejected
	}
	gw, found := s.Gateways.Get(r.Provider)
	if !found || r.Provider != provider {
		return "", ErrWebhookRejected
	}
	ev, err := gw.VerifyWebhook(gateway.Creds(r.Creds), h, body)
	if err != nil {
		if errors.Is(err, gateway.ErrBadPayload) {
			// Signed, but not something we can read: acknowledge so the gateway stops retrying a hopeless body.
			s.Log.WarnContext(ctx, "webhook: signed payload unreadable", "tenant_id", tenantID, "provider", provider)
			return WebhookIgnored, nil
		}
		s.Log.InfoContext(ctx, "webhook rejected", "tenant_id", tenantID, "provider", provider, "reason", err.Error())
		return "", ErrWebhookRejected
	}

	switch ev.Kind {
	case gateway.EventPaymentCaptured:
		_, err = s.settle(ctx, provider, ev.Payment, ip, "webhook")
	case gateway.EventPaymentFailed:
		err = s.recordFailed(ctx, provider, ev.Payment, ip)
	case gateway.EventRefundProcessed, gateway.EventRefundFailed:
		err = s.applyRefundEvent(ctx, tenantID, provider, ev)
	default:
		return WebhookIgnored, nil
	}
	switch {
	case errors.Is(err, ErrUnknownOrder), errors.Is(err, ErrPaymentMismatch), errors.Is(err, pgx.ErrNoRows):
		s.Log.WarnContext(ctx, "webhook: event matches no purchase of this tenant", "tenant_id", tenantID, "provider", provider,
			"event", string(ev.Kind), "gateway_event", ev.EventID, "error", err)
		return WebhookIgnored, nil
	case err != nil:
		return "", err // the gateway retries
	}
	return WebhookApplied, nil
}

// applyRefundEvent follows a refund the gateway reports. A refund we did not ask for (made by the shop in its own
// dashboard) is not ours to book: it matches no payment in refund_due and changes nothing. A refund can fail after the
// gateway accepted it, so a failure also applies to a payment recorded as refunded, when it names that refund.
func (s *Service) applyRefundEvent(ctx context.Context, tenantID int64, provider string, ev gateway.Event) error {
	var pay purchasedb.PurchasePayment
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		pay, err = purchasedb.New(tx).GetPaymentByProviderID(ctx, purchasedb.GetPaymentByProviderIDParams{
			TenantID: tenantID, Provider: provider, ProviderPaymentID: ev.Payment.ID})
		return err
	})
	if err != nil {
		return err
	}
	if ev.Kind == gateway.EventRefundFailed {
		switch pay.Status {
		case "refund_due", "refund_failed", "refunded":
			return s.refundFailedByGateway(ctx, tenantID, pay, ev.RefundID)
		}
		return nil
	}
	if pay.Status != "refund_due" && pay.Status != "refund_failed" {
		return nil
	}
	return s.finishRefund(ctx, tenantID, pay, ev.RefundID, "webhook")
}
