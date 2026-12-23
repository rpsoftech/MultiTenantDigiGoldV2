package recon

import (
	"context"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase"
)

// PurchaseSource shows the purchase module to the job as plain rows.
type PurchaseSource struct{ Svc *purchase.Service }

var _ Payments = PurchaseSource{}

func toPayments(in []purchase.ReconPayment) []Payment {
	out := make([]Payment, 0, len(in))
	for _, p := range in {
		out = append(out, Payment{UUID: p.PaymentUUID, PurchaseUUID: p.PurchaseUUID, Provider: p.Provider, ProviderPaymentID: p.ProviderPayment,
			Status: p.Status, AmountPaise: p.AmountPaise, Metal: p.Metal, QuantityMg: p.QuantityMg, CreditedInPurchase: p.CreditedInPurchase, PaidAt: p.PaidAt})
	}
	return out
}

// On implements Payments.
func (s PurchaseSource) On(ctx context.Context, from, to time.Time) ([]Payment, error) {
	rows, err := s.Svc.ReconPaymentsOn(ctx, from, to)
	return toPayments(rows), err
}

// ByIDs implements Payments.
func (s PurchaseSource) ByIDs(ctx context.Context, provider string, ids []string) ([]Payment, error) {
	rows, err := s.Svc.ReconPaymentsByIDs(ctx, provider, ids)
	return toPayments(rows), err
}

// LedgerSource shows the ledger to the job as plain rows. It only reads.
type LedgerSource struct{ R ledger.Reader }

var _ Ledger = LedgerSource{}

func toCredits(in []ledger.OnlineCredit) []Credit {
	out := make([]Credit, 0, len(in))
	for _, c := range in {
		out = append(out, Credit{Key: c.Key, TransactionUUID: c.TransactionUUID, Metal: c.Metal, AmountPaise: c.AmountPaise,
			QuantityMg: c.QuantityMg, EntryCount: c.EntryCount, Reversed: c.Reversed})
	}
	return out
}

// OnlineCreditsOn implements Ledger.
func (s LedgerSource) OnlineCreditsOn(ctx context.Context, from, to time.Time) ([]Credit, error) {
	rows, err := s.R.OnlineCreditsOn(ctx, from, to)
	return toCredits(rows), err
}

// OnlineCreditsByKeys implements Ledger.
func (s LedgerSource) OnlineCreditsByKeys(ctx context.Context, keys []string) ([]Credit, error) {
	rows, err := s.R.OnlineCreditsByKeys(ctx, keys)
	return toCredits(rows), err
}

// OnlineCreditsReversedIn implements Ledger.
func (s LedgerSource) OnlineCreditsReversedIn(ctx context.Context, from, to time.Time) ([]Credit, error) {
	rows, err := s.R.OnlineCreditsReversedIn(ctx, from, to)
	return toCredits(rows), err
}
