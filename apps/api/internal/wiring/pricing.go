package wiring

import (
	"github.com/redis/go-redis/v9"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
)

// newPricing builds the pricing service. Dynamic prices need the rate cache, so without Redis it returns nil and
// the pricing routes are not served.
func newPricing(pool *db.Pool, rc *redis.Client) *pricing.Service {
	if rc == nil {
		return nil
	}
	return &pricing.Service{Store: pricing.PGStore{Pool: pool}, Rates: pricing.RedisSource{Client: rc}}
}
