package server

import (
	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/counter"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/kyc"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/withdrawal"
)

// registerLedgerFlows mounts counter credits and withdrawals under /v1. Both need sign in, so they exist only
// when Auth is configured, and each only when its own service is.
func registerLedgerFlows(v1 fiber.Router, d Deps) {
	if d.Auth == nil {
		return
	}
	if d.KYC != nil {
		kyc.Routes(v1, d.KYC, d.Auth)
	}
	if d.Counter != nil {
		counter.Routes(v1, d.Counter, d.Auth)
	}
	if d.Purchase != nil {
		purchase.Routes(v1, d.Purchase, d.Auth)
	}
	if d.Withdrawal != nil {
		withdrawal.Routes(v1, d.Withdrawal, d.Auth)
	}
}
