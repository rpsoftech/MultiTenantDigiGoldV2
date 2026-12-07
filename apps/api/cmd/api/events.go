package main

import (
	"log/slog"

	"github.com/redis/go-redis/v9"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/otpdelivery"
)

// eventParts is what the request side and the consumer share.
type eventParts struct {
	Dispatcher *otpdelivery.Dispatcher
	Consumer   *events.Consumer
}

// newEventParts builds the outbox machinery on one Redis: the bus the requests publish to, the code store, and a
// consumer with the delivery handlers registered. A separate worker process would call this too and only run the
// consumer.
func newEventParts(pool *db.Pool, rc *redis.Client, sender notify.Sender, log *slog.Logger) eventParts {
	queue := events.RedisQueue{Client: rc}
	store := otpdelivery.Store{Client: rc}
	consumer := &events.Consumer{DB: pool, Queue: queue, Log: log}
	otpdelivery.Register(consumer, sender, store, pool, log)
	return eventParts{
		Dispatcher: &otpdelivery.Dispatcher{Store: store, Bus: &events.Bus{Queue: queue, Log: log}},
		Consumer:   consumer,
	}
}
