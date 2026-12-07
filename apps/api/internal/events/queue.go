package events

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/redis/go-redis/v9"
)

// Queue carries event refs from the commit to a consumer. It is only a wake up: the event itself lives in the
// database, so a lost message costs time (the recovery job republishes), never data.
type Queue interface {
	Push(ctx context.Context, r Ref) error
	// Pop waits up to wait for a ref. wait 0 does not block. ok is false when nothing arrived.
	Pop(ctx context.Context, wait time.Duration) (ref Ref, ok bool, err error)
}

// RedisQueue is a Redis list.
type RedisQueue struct {
	Client redis.Cmdable
	// Key is the list name. Empty means "events:queue".
	Key string
}

func (q RedisQueue) key() string {
	if q.Key != "" {
		return q.Key
	}
	return "events:queue"
}

// Push adds the ref to the list.
func (q RedisQueue) Push(ctx context.Context, r Ref) error {
	return q.Client.LPush(ctx, q.key(), r.String()).Err()
}

// Pop takes the oldest ref.
func (q RedisQueue) Pop(ctx context.Context, wait time.Duration) (Ref, bool, error) {
	var (
		msg string
		err error
	)
	if wait <= 0 {
		msg, err = q.Client.RPop(ctx, q.key()).Result()
	} else {
		var kv []string
		kv, err = q.Client.BRPop(ctx, wait, q.key()).Result()
		if err == nil && len(kv) == 2 {
			msg = kv[1]
		}
	}
	if errors.Is(err, redis.Nil) {
		return Ref{}, false, nil
	}
	if err != nil {
		return Ref{}, false, fmt.Errorf("events: pop: %w", err)
	}
	r, perr := ParseRef(msg)
	if perr != nil {
		return Ref{}, false, perr
	}
	return r, true, nil
}

// Bus publishes saved events after their transaction committed.
type Bus struct {
	Queue Queue
	Log   *slog.Logger
	// Timeout caps one publish, so a slow Redis cannot hold a request. Zero means two seconds.
	Timeout time.Duration
}

// Publish queues the events. A failure is returned and logged, and loses nothing: the events are committed, and the
// recovery job republishes them once Redis answers again. Callers on a request path ignore the error.
func (b *Bus) Publish(ctx context.Context, refs ...Ref) error {
	t := b.Timeout
	if t <= 0 {
		t = 2 * time.Second
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), t)
	defer cancel()
	var first error
	for _, r := range refs {
		if err := b.Queue.Push(ctx, r); err != nil {
			if first == nil {
				first = err
			}
			b.Log.WarnContext(ctx, "event publish failed, the recovery job will retry", "event", r.UUID, "error", err)
		}
	}
	return first
}
