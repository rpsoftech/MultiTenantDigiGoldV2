// Package sendlimit caps how many messages one tenant sends of each kind, so one tenant cannot use up the account
// that tenants share. The count is a rolling window in Redis, per tenant, kind and channel.
//
// A kind is either limited (a message over the limit is not sent) or essential: a code or a receipt that belongs to a
// movement of money or metal. An essential message is always sent; going over the limit only raises the alert.
package sendlimit

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/redis/go-redis/v9"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

// ErrLimited says a message was not sent because the tenant reached its limit for the kind.
var ErrLimited = errors.New("send limit reached")

// The default limits, per tenant, kind and channel in one window.
const (
	DefaultWindow = 24 * time.Hour
	// DefaultLoginMax is lower than the rest: anyone can ask for a login code, without signing in.
	DefaultLoginMax = 1000
	DefaultMax      = 5000
)

// alertEvery is how often one tenant, kind and channel may raise the alert while it stays over the limit.
const alertEvery = time.Hour

// Essential reports whether messages of the kind are sent even over the limit.
func Essential(kind string) bool {
	switch kind {
	case notify.KindOTPCounterCredit, notify.KindOTPWithdrawal,
		notify.KindReceiptCounterCredit, notify.KindReceiptWithdrawal,
		notify.KindPurchaseCompleted, notify.KindPurchaseRefunded, notify.KindSIPExecuted:
		return true
	}
	return false
}

// Decision is the answer for one message.
type Decision struct {
	// Send is false when the message must not go out.
	Send bool
	// Alert is true when the tenant is over the limit and nobody was told in the last hour.
	Alert bool
	// Max is the limit that applies to the kind.
	Max int
}

// Limiter counts messages. A nil Limiter allows everything.
type Limiter struct {
	Client redis.Scripter
	// Prefix is put before every key, like the event queue and the code store.
	Prefix string
	// Window, Max and PerKind default to DefaultWindow, DefaultMax and DefaultLoginMax for login codes.
	Window  time.Duration
	Max     int
	PerKind map[string]int
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
}

// take counts one message. KEYS: the window set, the alert marker. ARGV: now (ms), window (ms), limit, message id,
// essential (0 or 1), alert interval (ms). It returns {send, alert}. A message id that is already counted is a
// repeated try of the same message: it is allowed and not counted again.
var take = redis.NewScript(`
local now, window = tonumber(ARGV[1]), tonumber(ARGV[2])
redis.call('ZREMRANGEBYSCORE', KEYS[1], '-inf', now - window)
if redis.call('ZSCORE', KEYS[1], ARGV[4]) then return {1, 0} end
local over = redis.call('ZCARD', KEYS[1]) >= tonumber(ARGV[3])
local send = (not over) or ARGV[5] == '1'
if send then
  redis.call('ZADD', KEYS[1], now, ARGV[4])
  redis.call('PEXPIRE', KEYS[1], window)
end
local alert = 0
if over and redis.call('SET', KEYS[2], '1', 'NX', 'PX', ARGV[6]) then alert = 1 end
return {send and 1 or 0, alert}
`)

func (l *Limiter) max(kind string) int {
	if n, ok := l.PerKind[kind]; ok {
		return n
	}
	if kind == notify.KindOTPLogin {
		return DefaultLoginMax
	}
	if l.Max > 0 {
		return l.Max
	}
	return DefaultMax
}

// Take counts one message of the tenant. id identifies the message across retries (the event uuid). When the count
// cannot be read the message is allowed and the error returned: a Redis fault must not stop messages.
func (l *Limiter) Take(ctx context.Context, tenantID int64, kind string, ch notify.Channel, id string) (Decision, error) {
	if l == nil || l.Client == nil {
		return Decision{Send: true}, nil
	}
	window, now := l.Window, time.Now
	if window <= 0 {
		window = DefaultWindow
	}
	if l.Now != nil {
		now = l.Now
	}
	max := l.max(kind)
	essential := 0
	if Essential(kind) {
		essential = 1
	}
	// The braces keep both keys of one counter in the same cluster slot.
	key := fmt.Sprintf("%snotify:limit:{%d:%s:%s}", l.Prefix, tenantID, kind, ch)
	out, err := take.Run(ctx, l.Client, []string{key, key + ":alerted"}, now().UnixMilli(), window.Milliseconds(), max, id,
		essential, alertEvery.Milliseconds()).Int64Slice()
	if err == nil && len(out) != 2 {
		err = fmt.Errorf("unexpected answer %v", out)
	}
	if err != nil {
		return Decision{Send: true, Max: max}, fmt.Errorf("sendlimit: %w", err)
	}
	return Decision{Send: out[0] == 1, Alert: out[1] == 1, Max: max}, nil
}
