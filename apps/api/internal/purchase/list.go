package purchase

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/purchasedb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Page sizes of the purchase lists.
const (
	DefaultListLimit = 50
	MaxListLimit     = 100
)

// ErrNoFailedRefund is a retry asked for a purchase none of whose payments needs one.
var ErrNoFailedRefund = errors.New("purchase: no failed refund to retry")

// List returns the signed in customer's purchases, newest first. cursor is the uuid of the last purchase of the page
// before, empty for the first page. The second result is the cursor of the next page, empty at the end.
func (s *Service) List(ctx context.Context, p auth.Principal, limit int, cursor string) ([]Purchase, string, error) {
	if p.Type != auth.SubjectCustomer || p.CustomerID <= 0 {
		return nil, "", ErrForbidden
	}
	return s.page(ctx, limit, cursor, false, func(ctx context.Context, qs *purchasedb.Queries, tenantID int64, before *string, max int32) ([]purchasedb.Purchase, error) {
		return qs.ListPurchasesForCustomer(ctx, purchasedb.ListPurchasesForCustomerParams{
			TenantID: tenantID, CustomerID: p.CustomerID, BeforeUuid: before, MaxRows: max})
	})
}

// ListFailedRefunds returns the shop's purchases with a payment whose refund failed, newest first. It is for staff:
// each payment carries the gateway's payment id.
func (s *Service) ListFailedRefunds(ctx context.Context, limit int, cursor string) ([]Purchase, string, error) {
	return s.page(ctx, limit, cursor, true, func(ctx context.Context, qs *purchasedb.Queries, tenantID int64, before *string, max int32) ([]purchasedb.Purchase, error) {
		return qs.ListPurchasesWithFailedRefund(ctx, purchasedb.ListPurchasesWithFailedRefundParams{
			TenantID: tenantID, BeforeUuid: before, MaxRows: max})
	})
}

func (s *Service) page(ctx context.Context, limit int, cursor string, forStaff bool,
	read func(context.Context, *purchasedb.Queries, int64, *string, int32) ([]purchasedb.Purchase, error)) ([]Purchase, string, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, "", db.ErrNoTenant
	}
	var before *string
	if cursor != "" {
		if !txhttp.ValidUUID(cursor) {
			return nil, "", fmt.Errorf("%w: cursor", ErrBadRequest)
		}
		before = &cursor
	}
	if limit <= 0 {
		limit = DefaultListLimit
	}
	limit = min(limit, MaxListLimit)
	var out []Purchase
	next := ""
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		qs := purchasedb.New(tx)
		rows, err := read(ctx, qs, tenantID, before, int32(limit+1))
		if err != nil {
			return err
		}
		if len(rows) > limit {
			rows = rows[:limit]
			next = rows[limit-1].Uuid
		}
		ids := make([]int64, len(rows))
		for i, r := range rows {
			ids[i] = r.ID
		}
		pays, err := qs.ListPaymentsForPurchases(ctx, purchasedb.ListPaymentsForPurchasesParams{TenantID: tenantID, Ids: ids})
		if err != nil {
			return err
		}
		byPurchase := map[int64][]purchasedb.PurchasePayment{}
		for _, x := range pays {
			byPurchase[x.PurchaseID] = append(byPurchase[x.PurchaseID], x)
		}
		for _, r := range rows {
			v := s.view(r, byPurchase[r.ID])
			if forStaff {
				for i, x := range byPurchase[r.ID] {
					v.Payments[i].ProviderPaymentID = x.ProviderPaymentID
				}
			}
			out = append(out, v)
		}
		return nil
	})
	return out, next, err
}

// RetryRefund asks the worker to return the money of every payment of the purchase whose refund failed. It is safe to
// repeat: a key already used for this purchase changes nothing, only a payment in refund_failed moves, and the worker's
// gateway key is the same until the gateway reports another failed refund, so no payment is returned twice. A purchase
// with a refund already on its way or done answers as it is.
func (s *Service) RetryRefund(ctx context.Context, p auth.Principal, purchaseUUID, key, ip string) (Purchase, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Purchase{}, db.ErrNoTenant
	}
	if p.Type != auth.SubjectStaff || p.Role != auth.RoleOwner {
		return Purchase{}, ErrForbidden
	}
	if !txhttp.ValidUUID(purchaseUUID) {
		return Purchase{}, ErrNotFound
	}
	now := s.now()
	var refs []events.Ref
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		qs := purchasedb.New(tx)
		row, err := qs.GetPurchaseByUUID(ctx, purchasedb.GetPurchaseByUUIDParams{TenantID: tenantID, Uuid: purchaseUUID})
		if err != nil {
			return toPurchaseErr(err)
		}
		if _, err := qs.GetPurchaseByIDForUpdate(ctx, purchasedb.GetPurchaseByIDForUpdateParams{TenantID: tenantID, ID: row.ID}); err != nil {
			return err
		}
		pays, err := qs.ListPaymentsForPurchase(ctx, purchasedb.ListPaymentsForPurchaseParams{TenantID: tenantID, PurchaseID: row.ID})
		if err != nil {
			return err
		}
		for _, x := range pays {
			if x.RetryKey != nil && *x.RetryKey == key {
				return nil // this retry was taken already
			}
		}
		moved, err := qs.RetryFailedRefunds(ctx, purchasedb.RetryFailedRefundsParams{TenantID: tenantID, PurchaseID: row.ID, RetryKey: key, Now: now})
		if err != nil {
			return fmt.Errorf("purchase: retry refund: %w", err)
		}
		if len(moved) == 0 {
			for _, x := range pays {
				if x.Status == "refund_due" || x.Status == "refunded" {
					return nil
				}
			}
			return ErrNoFailedRefund
		}
		for _, pay := range moved {
			reason := ""
			if pay.SettleReason != nil {
				reason = *pay.SettleReason
			}
			ref, err := events.Save(ctx, tx, tenantID, EventRefundRequested, RefundRequested{PaymentUUID: pay.Uuid, Reason: reason})
			if err != nil {
				return err
			}
			refs = append(refs, ref)
			if err := audit.Append(ctx, tx, tenantID, now, audit.Entry{
				ActorType: "staff", ActorID: p.StaffID, Action: "purchase_refund_retried", Entity: "purchase", EntityID: row.ID, IP: ip,
				Detail: map[string]any{"payment": pay.Uuid, "provider": pay.Provider, "amount_paise": pay.AmountPaise}}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return Purchase{}, err
	}
	s.publish(ctx, refs)
	return s.load(ctx, purchaseUUID)
}
