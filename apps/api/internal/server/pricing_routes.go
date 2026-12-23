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
	// Quotes belong to a signed in customer: the same checks as the other customer routes run before Customer reads
	// who that is.
	if d.Customer != nil && d.Auth != nil {
		v1.Use("/quotes", d.Auth.RequireAuth(), d.Auth.RequireCustomer())
	}
	pricing.Routes(v1, d.Pricing, d.Customer, d.Logger)
}
