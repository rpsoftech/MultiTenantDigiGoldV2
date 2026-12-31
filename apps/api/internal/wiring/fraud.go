package wiring

import (
	"log/slog"

	"github.com/redis/go-redis/v9"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/fraud"
)

// newFraud builds the fraud service for the API (review routes and the withdrawal check) and for the worker (the scan
// job). It saves events and, when Redis is there, publishes them after the commit; without Redis the recovery job
// of the worker publishes them.
func newFraud(cfg config.Config, pool *db.Pool, rc *redis.Client, log *slog.Logger) *fraud.Service {
	svc := &fraud.Service{Pool: pool, Log: log}
	if rc != nil {
		svc.Bus = &events.Bus{Queue: queueFor(rc, cfg.EventsPrefix), Log: log}
	}
	return svc
}
