package wiring

import (
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
)

// wirePricingAdmin adds the owner's pricing settings routes. They need only the database.
func wirePricingAdmin(deps *server.Deps, pool *db.Pool) {
	deps.PricingAdmin = &pricing.Admin{Pool: pool}
}
