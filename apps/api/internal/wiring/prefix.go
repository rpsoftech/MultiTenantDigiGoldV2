package wiring

import (
	"context"
	"fmt"

	"github.com/redis/go-redis/v9"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
)

// prefixMarker is the one Redis key that is not prefixed. It records which prefix the event queue and the one time
// code store use on this Redis.
const prefixMarker = "digigold:events:redis_prefix"

func queueFor(rc *redis.Client, prefix string) events.RedisQueue {
	return events.RedisQueue{Client: rc, Key: prefix + "events:queue"}
}

// assertSharedPrefix makes the API and the worker agree on EVENTS_REDIS_PREFIX. The API pushes to a list and the
// worker pops from it: with different prefixes every event waits for the recovery job and one time codes are held
// where the worker does not look. The first process to start records its prefix; a process with another one
// refuses to start. To change the prefix on purpose, stop both processes and delete the marker key.
func assertSharedPrefix(ctx context.Context, rc *redis.Client, prefix string) error {
	if err := rc.SetNX(ctx, prefixMarker, prefix, 0).Err(); err != nil {
		return fmt.Errorf("redis prefix check: %w", err)
	}
	got, err := rc.Get(ctx, prefixMarker).Result()
	if err != nil {
		return fmt.Errorf("redis prefix check: %w", err)
	}
	if got != prefix {
		return fmt.Errorf("EVENTS_REDIS_PREFIX is %q here but %q on the other process using this Redis: the API and the worker must use the same value (to change it, stop both and delete the key %s)", prefix, got, prefixMarker)
	}
	return nil
}
