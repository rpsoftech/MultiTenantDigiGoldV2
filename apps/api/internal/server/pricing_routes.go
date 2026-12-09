package server

import (
	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
)

// registerPricing mounts the pricing endpoints under /v1. It does nothing when pricing is not configured.
func registerPricing(v1 fiber.Router, d Deps) {
	if d.Pricing == nil {
		return
	}
	pricing.Routes(v1, d.Pricing, d.Customer, d.Logger)
}
