package events

import "context"

// EventBus is what a module needs to take part in events, and nothing else: publish what it saved, and subscribe a
// handler to an event type. Modules depend on this interface, not on Redis or on the outbox tables, so the transport
// can change (a broker, another process) without touching them. Saving an event in the caller's transaction stays
// events.Save: it is part of the change and cannot leave the database.
//
// Event type names are versioned and documented in docs/events.md.
type EventBus interface {
	// Publish announces saved events after their transaction committed. A failure loses nothing: the recovery job
	// republishes events nobody processed.
	Publish(ctx context.Context, refs ...Ref) error
	// Subscribe registers the handler of one event type. Delivery is at least once, so handlers must be idempotent.
	// A type has one handler: a second Subscribe for it panics.
	Subscribe(eventType string, h Handler)
}

// OutboxBus is the EventBus of today: events are rows in the outbox table, Bus wakes consumers through a Redis list,
// and Consumer claims them and runs the handlers.
type OutboxBus struct {
	Bus      *Bus
	Consumer *Consumer
}

var _ EventBus = (*OutboxBus)(nil)

// Publish implements EventBus.
func (o *OutboxBus) Publish(ctx context.Context, refs ...Ref) error {
	return o.Bus.Publish(ctx, refs...)
}

// Subscribe implements EventBus.
func (o *OutboxBus) Subscribe(eventType string, h Handler) { o.Consumer.Handle(eventType, h) }
