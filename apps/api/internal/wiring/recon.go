package wiring

import (
	"log/slog"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/recon"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/vendorbuy"
)

// newReconReader builds the read side of the reports for the API. It needs only the database.
func newReconReader(pool *db.Pool, log *slog.Logger) *recon.Service {
	return &recon.Service{DB: pool, Log: log}
}

// newReconJob builds the daily reconciliation job. Without the credential service no tenant has a gateway, so there
// is nothing to compare and the job is left out. The vendor side reads our own vendor orders.
func newReconJob(pool *db.Pool, tc *tenantconfig.Service, log *slog.Logger) (*recon.Service, error) {
	if tc == nil {
		return nil, nil
	}
	reg, err := paymentGateways()
	if err != nil {
		return nil, err
	}
	return &recon.Service{DB: pool, Creds: tc, Gateways: reg, Log: log,
		Payments: recon.PurchaseSource{Svc: &purchase.Service{DB: pool}}, Ledger: recon.LedgerSource{R: ledger.Reader{DB: pool}},
		Vendor: recon.OrderCheck{Sales: ledger.Reader{DB: pool}, Quotes: pricing.Reader{DB: pool}, Orders: vendorbuy.Reader{DB: pool}}}, nil
}
