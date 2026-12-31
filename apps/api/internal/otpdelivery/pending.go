package otpdelivery

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
)

// A pending entry is what a code stands for when the database must hold nothing until the code is entered. It lives
// in Redis beside the held code, for one tenant, and ends with its expiry. Unlike the held code it outlives delivery.

func (s Store) pendingKey(tenantID int64, id string) string {
	return fmt.Sprintf("%sotp:pending:%d:%s", s.Prefix, tenantID, id)
}

// PutPending keeps value for ttl.
func (s Store) PutPending(ctx context.Context, tenantID int64, id string, value []byte, ttl time.Duration) error {
	key := s.pendingKey(tenantID, id)
	_, err := s.Client.TxPipelined(ctx, func(p redis.Pipeliner) error {
		p.HSet(ctx, key, "value", value)
		p.PExpire(ctx, key, max(ttl, time.Second))
		return nil
	})
	if err != nil {
		return fmt.Errorf("otpdelivery: keep pending entry: %w", err)
	}
	return nil
}

// tryPending counts a try and reads the entry in one step, so tries made at once cannot share a number and a try
// never brings an expired entry back.
var tryPending = redis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 0 then return false end
return {redis.call('HINCRBY', KEYS[1], 'tries', 1), redis.call('HGET', KEYS[1], 'value')}`)

// TryPending reads the entry for one try at its code. tries counts this one. ok is false when there is no entry.
func (s Store) TryPending(ctx context.Context, tenantID int64, id string) (value []byte, tries int64, ok bool, err error) {
	out, err := tryPending.Run(ctx, s.Client, []string{s.pendingKey(tenantID, id)}).Slice()
	if errors.Is(err, redis.Nil) {
		return nil, 0, false, nil
	}
	if err != nil {
		return nil, 0, false, fmt.Errorf("otpdelivery: read pending entry: %w", err)
	}
	if len(out) == 2 {
		n, isNum := out[0].(int64)
		v, isText := out[1].(string)
		if isNum && isText {
			return []byte(v), n, true, nil
		}
	}
	return nil, 0, false, errors.New("otpdelivery: unreadable pending entry")
}

// DeletePending removes an entry.
func (s Store) DeletePending(ctx context.Context, tenantID int64, id string) error {
	if err := s.Client.Del(ctx, s.pendingKey(tenantID, id)).Err(); err != nil {
		return fmt.Errorf("otpdelivery: drop pending entry: %w", err)
	}
	return nil
}
