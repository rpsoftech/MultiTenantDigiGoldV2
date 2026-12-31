package wiring

import (
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
)

// newPricing builds the pricing service. Dynamic prices need the rate cache, so without Redis it returns nil and
// the pricing routes are not served. maxRateAge is how old the vendor rate may be (RATE_MAX_AGE_SECONDS).
func newPricing(pool *db.Pool, rc *redis.Client, maxRateAge time.Duration) *pricing.Service {
	if rc == nil {
		return nil
	}
	return &pricing.Service{Store: pricing.PGStore{Pool: pool}, Rates: pricing.RedisSource{Client: rc}, MaxRateAge: maxRateAge}
}

// signedInCustomer is who the quote routes act for. The server authenticates the request before they run, so this
// only reads the result, and answers false for anything but a customer session.
func signedInCustomer(c fiber.Ctx) (string, bool) {
	p, ok := auth.PrincipalFrom(c.Context())
	if !ok || p.Type != auth.SubjectCustomer {
		return "", false
	}
	return p.SubjectUUID, true
}
