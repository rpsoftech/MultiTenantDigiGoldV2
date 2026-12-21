package purchase

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/purchasedb"
)

// ReconPayment is one gateway payment as the daily reconciliation reads it: public ids, amounts and the status we
// recorded. It holds no customer data.
type ReconPayment struct {
	PaymentUUID, PurchaseUUID string
	Provider, ProviderPayment string
	// Status is the purchase_payments status (failed, credited, refund_due, refunded, refund_failed).
	Status      string
	AmountPaise int64
	Metal       string
	// QuantityMg is the metal the purchase locked.
	QuantityMg int64
	// CreditedInPurchase is how many payments of the same purchase are in status credited. More than one is a double credit.
	CreditedInPurchase int
	// PaidAt is the gateway's time of the payment, or our own when the gateway gave none.
	PaidAt time.Time
}

// ReconPaymentsOn lists the tenant's payments whose time is in [from, to). The tenant comes from ctx.
func (s *Service) ReconPaymentsOn(ctx context.Context, from, to time.Time) ([]ReconPayment, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	var out []ReconPayment
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := purchasedb.New(tx).ListPaymentsForRecon(ctx, purchasedb.ListPaymentsForReconParams{TenantID: tenantID, FromTime: &from, ToTime: &to})
		for _, r := range rows {
			out = append(out, ReconPayment{PaymentUUID: r.PaymentUuid, PurchaseUUID: r.PurchaseUuid, Provider: r.Provider,
				ProviderPayment: r.ProviderPaymentID, Status: r.Status, AmountPaise: r.AmountPaise, Metal: r.Metal,
				QuantityMg: r.QuantityMg, CreditedInPurchase: int(r.CreditedInPurchase), PaidAt: r.PaidAt})
		}
		return err
	})
	return out, err
}

// ReconPaymentsByIDs lists the tenant's payments of one provider under the given gateway payment ids.
func (s *Service) ReconPaymentsByIDs(ctx context.Context, provider string, ids []string) ([]ReconPayment, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	if len(ids) == 0 {
		return nil, nil
	}
	var out []ReconPayment
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := purchasedb.New(tx).ListPaymentsByProviderIDs(ctx, purchasedb.ListPaymentsByProviderIDsParams{TenantID: tenantID, Provider: provider, Ids: ids})
		for _, r := range rows {
			out = append(out, ReconPayment{PaymentUUID: r.PaymentUuid, PurchaseUUID: r.PurchaseUuid, Provider: r.Provider,
				ProviderPayment: r.ProviderPaymentID, Status: r.Status, AmountPaise: r.AmountPaise, Metal: r.Metal,
				QuantityMg: r.QuantityMg, CreditedInPurchase: int(r.CreditedInPurchase), PaidAt: r.PaidAt})
		}
		return err
	})
	return out, err
}

// LedgerKey is the ledger idempotency key of the credit for a gateway payment.
func LedgerKey(provider, paymentID string) string { return ledgerKey(provider, paymentID) }

// ParseLedgerKey is the inverse of LedgerKey. ok is false for a key that is not an online purchase key.
func ParseLedgerKey(key string) (provider, paymentID string, ok bool) {
	const prefix = "online_purchase:"
	if len(key) <= len(prefix) || key[:len(prefix)] != prefix {
		return "", "", false
	}
	rest := key[len(prefix):]
	for i := 0; i < len(rest); i++ {
		if rest[i] == ':' {
			if i == 0 || i == len(rest)-1 {
				return "", "", false
			}
			return rest[:i], rest[i+1:], true
		}
	}
	return "", "", false
}
