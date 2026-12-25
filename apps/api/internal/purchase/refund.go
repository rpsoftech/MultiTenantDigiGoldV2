package purchase

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notifydelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/purchasedb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/telemetry"
)

// EventRefundRequested asks the worker to return a captured payment in full. Version 1 of its payload is
// RefundRequested. The handler calls the gateway, so it runs in the worker, never in a request.
const EventRefundRequested = "purchase.refund_requested"

// RefundRequested is the payload of EventRefundRequested. It holds ids and a reason, never credentials.
type RefundRequested struct {
	PaymentUUID string `json:"payment_uuid"`
	Reason      string `json:"reason"`
}

// Register adds the refund handler to the consumer.
func Register(c *events.Consumer, s *Service) {
	p := events.PolicyMoney
	c.Handle(EventRefundRequested, events.Handler{Run: s.runRefund, Failed: s.refundGaveUp, Policy: p})
}

// runRefund returns the money of one payment. It is safe to run twice: a payment that is already refunded is left
// alone, and the gateway call carries an idempotency key built from the payment (refundKey), so a crash between the gateway's
// answer and our record cannot refund twice.
func (s *Service) runRefund(ctx context.Context, ev events.Event) error {
	var in RefundRequested
	if err := json.Unmarshal(ev.Payload, &in); err != nil || in.PaymentUUID == "" {
		return events.Permanent(fmt.Errorf("purchase: bad refund event payload"))
	}
	ctx = db.WithTenantID(ctx, ev.TenantID)
	pay, err := s.paymentByUUID(ctx, ev.TenantID, in.PaymentUUID)
	if errors.Is(err, pgx.ErrNoRows) {
		return events.Permanent(fmt.Errorf("purchase: payment %s not found", in.PaymentUUID))
	}
	if err != nil {
		return err
	}
	switch pay.Status {
	case "refunded":
		return nil
	case "refund_due":
	default:
		return events.Permanent(fmt.Errorf("purchase: payment %s is %s, not refund_due", in.PaymentUUID, pay.Status))
	}
	gw, creds, err := s.gatewayFor(ctx)
	if errors.Is(err, ErrNotConfigured) || errors.Is(err, ErrProvider) {
		return events.Permanent(err) // the shop removed its gateway: staff must refund by hand
	}
	if err != nil {
		return err
	}
	if gw.Name() != pay.Provider {
		return events.Permanent(fmt.Errorf("purchase: payment %s was taken by %s but the shop now uses %s", in.PaymentUUID, pay.Provider, gw.Name()))
	}
	gctx, cancel := s.gwCtx(ctx)
	ref, err := gw.Refund(gctx, creds, gateway.RefundRequest{PaymentID: pay.ProviderPaymentID, AmountPaise: pay.AmountPaise, Key: refundKey(pay)})
	cancel()
	switch {
	case errors.Is(err, gateway.ErrRejected), errors.Is(err, gateway.ErrNotFound):
		return events.Permanent(fmt.Errorf("purchase: gateway refused the refund of %s: %w", in.PaymentUUID, err))
	case err != nil:
		return fmt.Errorf("purchase: refund of %s: %w", in.PaymentUUID, err) // retried with a growing wait
	}
	return s.finishRefund(ctx, ev.TenantID, pay, ref.ID, "worker")
}

// refundKey is the gateway's idempotency key of a refund: the payment's uuid. After the gateway reported a refund as
// failed, the same key would only return that failed refund, so the next try has a key of its own, built from both.
func refundKey(pay purchasedb.PurchasePayment) string {
	if pay.ProviderRefundID == nil {
		return pay.Uuid
	}
	return uuid.NewSHA1(uuid.NameSpaceOID, []byte(pay.Uuid+":"+*pay.ProviderRefundID)).String()
}

// refundGaveUp runs after the last try: the payment is marked so staff see it, and the money stays captured.
func (s *Service) refundGaveUp(ctx context.Context, ev events.Event, cause error) error {
	var in RefundRequested
	if err := json.Unmarshal(ev.Payload, &in); err != nil || in.PaymentUUID == "" {
		return nil
	}
	ctx = db.WithTenantID(ctx, ev.TenantID)
	now := s.now()
	marked := false
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		qs := purchasedb.New(tx)
		pay, err := qs.GetPaymentByUUID(ctx, purchasedb.GetPaymentByUUIDParams{TenantID: ev.TenantID, Uuid: in.PaymentUUID})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if _, err := qs.GetPurchaseByIDForUpdate(ctx, purchasedb.GetPurchaseByIDForUpdateParams{TenantID: ev.TenantID, ID: pay.PurchaseID}); err != nil {
			return err
		}
		if _, err := qs.MarkPaymentRefundFailed(ctx, purchasedb.MarkPaymentRefundFailedParams{TenantID: ev.TenantID, ID: pay.ID, Now: now}); errors.Is(err, pgx.ErrNoRows) {
			return nil // already refunded or already marked
		} else if err != nil {
			return err
		}
		marked = true
		return audit.Append(ctx, tx, ev.TenantID, now, audit.Entry{
			ActorType: "system", Action: "purchase_refund_failed", Entity: "purchase", EntityID: pay.PurchaseID, IP: "127.0.0.1",
			Detail: map[string]any{"payment": pay.Uuid, "provider": pay.Provider, "error": short(cause)}})
	})
	if err == nil && marked {
		telemetry.PaymentRefund(ctx, telemetry.RefundFailed)
	}
	return err
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func short(err error) string {
	if err == nil {
		return ""
	}
	m := err.Error()
	if len(m) > 200 {
		m = m[:200]
	}
	return m
}

func (s *Service) paymentByUUID(ctx context.Context, tenantID int64, id string) (purchasedb.PurchasePayment, error) {
	var row purchasedb.PurchasePayment
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		row, err = purchasedb.New(tx).GetPaymentByUUID(ctx, purchasedb.GetPaymentByUUIDParams{TenantID: tenantID, Uuid: id})
		return err
	})
	return row, err
}

// finishRefund records a refund the gateway made. The order is locked first, as everywhere, then the payment moves
// from refund_due (or refund_failed, when staff retried) to refunded. A payment that is already refunded is left
// alone, so the worker and the gateway's refund webhook can both arrive.
func (s *Service) finishRefund(ctx context.Context, tenantID int64, pay purchasedb.PurchasePayment, refundID, via string) error {
	now := s.now()
	var refs []events.Ref
	recorded := false
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		qs := purchasedb.New(tx)
		pur, err := qs.GetPurchaseByIDForUpdate(ctx, purchasedb.GetPurchaseByIDForUpdateParams{TenantID: tenantID, ID: pay.PurchaseID})
		if err != nil {
			return err
		}
		done, err := qs.MarkPaymentRefunded(ctx, purchasedb.MarkPaymentRefundedParams{
			TenantID: tenantID, ID: pay.ID, ProviderRefundID: &refundID, Now: &now})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // refunded already
		}
		if err != nil {
			return fmt.Errorf("purchase: mark refunded: %w", err)
		}
		recorded = true
		reason := ""
		if done.SettleReason != nil {
			reason = *done.SettleReason
		}
		cust, err := qs.GetCustomerUUID(ctx, pur.CustomerID)
		if err != nil {
			return err
		}
		ref, err := s.Notify.Enqueue(ctx, tx, tenantID, notifydelivery.Request{
			Kind: notify.KindPurchaseRefunded, CustomerUUID: cust,
			Params: map[string]string{"paid": notify.Rupees(done.AmountPaise), "date": notify.When(now), "reason": reason}})
		if err != nil {
			return err
		}
		refs = append(refs, ref)
		if ref, err = events.Save(ctx, tx, tenantID, EventRefunded, RefundedPayload{PurchaseUUID: pur.Uuid, PaymentUUID: done.Uuid,
			CustomerUUID: cust, Metal: string(pur.Metal), AmountPaise: done.AmountPaise, RefundedAt: now}); err != nil {
			return err
		}
		refs = append(refs, ref)
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "system", Action: "purchase_refunded", Entity: "purchase", EntityID: pur.ID, IP: "127.0.0.1",
			Detail: map[string]any{"payment": done.Uuid, "provider": done.Provider, "refund": refundID, "via": via,
				"amount_paise": done.AmountPaise, "reason": reason}})
	})
	if err != nil {
		return err
	}
	if recorded {
		telemetry.PaymentRefund(ctx, telemetry.RefundDone)
	}
	s.publish(ctx, refs)
	return nil
}

// refundFailedByGateway marks a refund the gateway reported as failed after accepting it.
func (s *Service) refundFailedByGateway(ctx context.Context, tenantID int64, pay purchasedb.PurchasePayment, refundID string) error {
	now := s.now()
	marked := false
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		qs := purchasedb.New(tx)
		if _, err := qs.GetPurchaseByIDForUpdate(ctx, purchasedb.GetPurchaseByIDForUpdateParams{TenantID: tenantID, ID: pay.PurchaseID}); err != nil {
			return err
		}
		if _, err := qs.MarkPaymentRefundFailed(ctx, purchasedb.MarkPaymentRefundFailedParams{
			TenantID: tenantID, ID: pay.ID, RefundID: nonEmpty(refundID), Now: now}); errors.Is(err, pgx.ErrNoRows) {
			return nil
		} else if err != nil {
			return err
		}
		marked = true
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "system", Action: "purchase_refund_failed", Entity: "purchase", EntityID: pay.PurchaseID, IP: "127.0.0.1",
			Detail: map[string]any{"payment": pay.Uuid, "provider": pay.Provider, "refund": refundID, "via": "webhook"}})
	})
	if err == nil && marked {
		telemetry.PaymentRefund(ctx, telemetry.RefundFailed)
	}
	return err
}
