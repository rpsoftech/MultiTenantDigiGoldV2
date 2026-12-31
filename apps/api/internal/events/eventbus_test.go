package events_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
)

// A module that only knows the interface can subscribe, and what another publishes reaches it.
func TestEventBusPublishAndSubscribe(t *testing.T) {
	r := newRig(t)
	var bus events.EventBus = &events.OutboxBus{Bus: r.w.Bus, Consumer: r.w.Consumer}

	var got atomic.Int32
	bus.Subscribe("test.bus.hello", events.Handler{Run: func(_ context.Context, ev events.Event) error {
		got.Add(1)
		return nil
	}})
	ref := r.save(t, r.a, "test.bus.hello", map[string]any{"n": 1}, true)
	if err := bus.Publish(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	if _, err := r.w.Consumer.Drain(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got.Load() != 1 {
		t.Fatalf("handler ran %d times", got.Load())
	}
	if _, processed, _, _ := r.row(t, ref.UUID); !processed {
		t.Fatal("event not processed")
	}
}

func TestEventBusSecondSubscriberPanics(t *testing.T) {
	r := newRig(t)
	bus := &events.OutboxBus{Bus: r.w.Bus, Consumer: r.w.Consumer}
	h := events.Handler{Run: func(context.Context, events.Event) error { return nil }}
	bus.Subscribe("test.bus.once", h)
	defer func() {
		if recover() == nil {
			t.Fatal("duplicate subscription accepted")
		}
	}()
	bus.Subscribe("test.bus.once", h)
}
