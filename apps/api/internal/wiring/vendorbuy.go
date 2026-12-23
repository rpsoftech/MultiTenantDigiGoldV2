package wiring

import (
	"log/slog"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/vendorbuy"
)

// newVendorBuys builds the job that buys dynamic price sales from the vendor. It always runs: a missing address or
// credential service must show as waiting orders and alerts, not as a job that is quietly off.
func newVendorBuys(cfg config.Config, pool *db.Pool, tc *tenantconfig.Service, log *slog.Logger) *vendorbuy.Service {
	s := &vendorbuy.Service{DB: pool, BaseURL: cfg.VendorAPIURL, Log: log}
	if tc != nil {
		s.Creds = tc
	}
	if cfg.VendorAPIURL == "" {
		log.Warn("VENDOR_API_URL is not set: dynamic price sales are queued but not bought from the vendor")
	}
	return s
}
