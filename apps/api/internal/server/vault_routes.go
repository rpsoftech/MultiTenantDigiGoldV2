package server

import (
	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
)

// registerVault mounts the customer's own wallet reads and savings plans, and the shop's reports, under /v1. All need
// sign in.
func registerVault(v1 fiber.Router, d Deps) {
	if d.Auth == nil {
		return
	}
	if d.Wallet != nil {
		ledger.Routes(v1, *d.Wallet, d.Auth, d.Logger)
		ledger.AdminRoutes(v1, *d.Wallet, d.Auth, d.Logger)
	}
	if d.Plans != nil {
		d.Plans(v1, d.Auth)
	}
}
