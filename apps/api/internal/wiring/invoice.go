package wiring

import (
	"log/slog"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/invoice"
)

// newInvoices builds the invoice and statement service. The download links are signed with a key derived from
// AUTH_SECRET, so the routes need sign in anyway and no further setting.
func newInvoices(cfg config.Config, pool *db.Pool, log *slog.Logger) *invoice.Service {
	return &invoice.Service{DB: pool, Log: log, Signer: invoice.Signer{Key: invoice.DeriveKey([]byte(cfg.AuthSecret))}}
}
