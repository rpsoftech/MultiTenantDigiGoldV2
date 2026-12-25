package wiring

import (
	"log/slog"

	"github.com/redis/go-redis/v9"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify/sendlimit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notifydelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/otpdelivery"
)

// eventParts is what the request side uses: it saves events and publishes them. The API builds only this.
type eventParts struct {
	Dispatcher *otpdelivery.Dispatcher
	// Notifier queues customer messages. Ingestor applies provider delivery callbacks.
	Notifier *notifydelivery.Notifier
	Ingestor *notifydelivery.Ingestor
}

// newEventParts builds the request side of the outbox on one Redis: the bus the requests publish to and the code
// store. It never consumes: the worker process does (newConsumer).
func newEventParts(pool *db.Pool, rc *redis.Client, prefix string, np notifyParts, log *slog.Logger) eventParts {
	store := otpdelivery.Store{Client: rc, Prefix: prefix}
	bus := &events.Bus{Queue: queueFor(rc, prefix), Log: log}
	return eventParts{
		Dispatcher: &otpdelivery.Dispatcher{Store: store, Bus: bus},
		Notifier:   &notifydelivery.Notifier{Bus: bus},
		Ingestor:   &notifydelivery.Ingestor{DB: pool, Registry: np.Registry, Log: log},
	}
}

// newConsumer builds the consumer with the delivery handlers registered. Only the worker runs it. A nil sender
// leaves the one time code handler out.
func newConsumer(pool *db.Pool, rc *redis.Client, prefix string, sender notify.Sender, np notifyParts, log *slog.Logger) *events.Consumer {
	consumer := &events.Consumer{DB: pool, Queue: queueFor(rc, prefix), Log: log}
	limits := &sendlimit.Limiter{Client: rc, Prefix: prefix}
	if sender != nil {
		otpdelivery.Register(consumer, sender, otpdelivery.Store{Client: rc, Prefix: prefix}, pool, log, otpdelivery.WithLimits(limits))
	}
	notifydelivery.Register(consumer, &notifydelivery.Handler{DB: pool, Providers: np.InUse, Log: log, Limits: limits})
	return consumer
}
