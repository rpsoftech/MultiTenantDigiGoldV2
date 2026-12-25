package vendorapp

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"
)

// FeedRate is one price sent by a rate feed, in paise per gram. A zero AsOf means the time it arrived.
type FeedRate struct {
	Metal      string
	RatePaiseG int64
	AsOf       time.Time
}

// RateFeed is a source of vendor rates. Run connects, hands every rate to emit and blocks until the connection ends
// or ctx is cancelled. The runner calls Run again after a pause, so an adapter does not reconnect by itself. A
// connection that has gone quiet must end too: an adapter sets its own read deadline from the provider's heartbeat.
// The errors of Run are logged, so they must not carry credentials.
type RateFeed interface {
	Run(ctx context.Context, emit func(FeedRate)) error
}

// FakeFeedName is the feed that makes its prices up. It is refused in production.
const FakeFeedName = "fake"

// rateFeeds is the registry of feed adapters, keyed by provider name. A real provider registers here.
var rateFeeds = map[string]func() RateFeed{
	FakeFeedName: func() RateFeed { return &FakeFeed{} },
}

// NewRateFeed returns the feed of that name, or nil for an empty name: rates are then only typed by the operator.
func NewRateFeed(name, env string) (RateFeed, error) {
	if name == "" {
		return nil, nil
	}
	build, ok := rateFeeds[name]
	if !ok {
		return nil, fmt.Errorf("VENDOR_RATE_FEED %q is not supported", name)
	}
	if name == FakeFeedName && env == "production" {
		return nil, errors.New("VENDOR_RATE_FEED=fake is not allowed when APP_ENV=production")
	}
	return build(), nil
}

// FeedRunner keeps a feed connected and publishes what it sends, the same way as a rate typed by the operator: it is
// stored, then forwarded to the rate service. The rate with the newest as_of wins, whoever sent it.
type FeedRunner struct {
	Name    string // provider name, stored on every rate as "feed:<name>"
	Feed    RateFeed
	Service *Service
	Log     *slog.Logger
	// MinDelay and MaxDelay bound the pause before connecting again. It doubles while the feed sends
	// no usable rate. Zero means 1 and 30 seconds.
	MinDelay, MaxDelay time.Duration
	// jumping holds the metals whose refused jump has been alerted and that have had no accepted rate since.
	jumping sync.Map
}

// Run connects, and connects again whenever the connection ends, until ctx is cancelled.
func (r *FeedRunner) Run(ctx context.Context) {
	minDelay, maxDelay := r.MinDelay, r.MaxDelay
	if minDelay <= 0 {
		minDelay = time.Second
	}
	if maxDelay <= 0 {
		maxDelay = 30 * time.Second
	}
	delay := minDelay
	for ctx.Err() == nil {
		received, err := r.connect(ctx)
		if ctx.Err() != nil {
			return
		}
		if received {
			delay = minDelay
		}
		r.Log.Warn("rate feed disconnected, connecting again", "feed", r.Name, "in", delay.String(), "error", err)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, maxDelay)
	}
}

// connect runs one connection. A panic in an adapter ends the connection, not the order API beside it.
func (r *FeedRunner) connect(ctx context.Context) (received bool, err error) {
	var got atomic.Bool
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("vendor: rate feed panicked: %v", p)
		}
		received = got.Load()
	}()
	return false, r.Feed.Run(ctx, func(fr FeedRate) {
		if r.publish(ctx, fr) {
			got.Store(true)
		}
	})
}

// publish stores and forwards one rate. A refused or failed rate is logged and the connection stays. usable is false for
// a rate that makes no sense: a feed that sends nothing else is as broken as a silent one. An older rate, or one the
// database did not take, says nothing against the feed. Nor does a jump: it is well formed, and after a real market
// move every rate is one until a person confirms it, so the feed must be connected again quickly when it drops.
func (r *FeedRunner) publish(ctx context.Context, fr FeedRate) (usable bool) {
	pctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var asOf *time.Time
	if !fr.AsOf.IsZero() {
		asOf = &fr.AsOf
	}
	_, fwdErr, err := r.Service.PublishRate(pctx, "feed:"+r.Name, fr.Metal, fr.RatePaiseG, asOf)
	var jump *RateJumpError
	switch {
	case ctx.Err() != nil:
	case errors.Is(err, ErrOlderRate): // a newer rate, typed or sent before, stays
		r.Log.Debug("rate from the feed is older than the published one", "feed", r.Name, "metal", fr.Metal)
	case errors.As(err, &jump): // nothing is stored or forwarded, so the published rate gets old
		if _, alerted := r.jumping.LoadOrStore(fr.Metal, true); !alerted {
			r.Log.Error("ALERT rate from the feed refused: too far from the last published rate", "feed", r.Name,
				"metal", fr.Metal, "rate_paise_g", jump.RatePaiseG, "last_rate_paise_g", jump.LastPaiseG, "limit_bp", jump.LimitBP)
		}
	case err != nil:
		r.Log.Error("rate from the feed not stored", "feed", r.Name, "metal", fr.Metal, "error", err)
	case fwdErr != nil:
		r.Log.Warn("rate stored but not forwarded", "feed", r.Name, "metal", fr.Metal, "error", fwdErr)
	}
	if err == nil {
		r.jumping.Delete(fr.Metal) // the outage is over: the next refused jump alerts again
	}
	return !errors.Is(err, ErrBadMetal) && !errors.Is(err, ErrBadRate) && !errors.Is(err, ErrBadTime)
}

// FakeFeed sends a made up price for each metal at an interval. For tests and for local and staging use only.
type FakeFeed struct {
	Every time.Duration // zero means 5 seconds
	down  atomic.Bool
}

// SetDown ends the connection and refuses new ones until it is set back, as a provider outage would.
func (f *FakeFeed) SetDown(down bool) { f.down.Store(down) }

// Run implements RateFeed.
func (f *FakeFeed) Run(ctx context.Context, emit func(FeedRate)) error {
	every := f.Every
	if every <= 0 {
		every = 5 * time.Second
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if f.down.Load() {
			return errors.New("vendor: fake feed is down")
		}
		emit(FeedRate{Metal: Gold, RatePaiseG: 720_000})
		emit(FeedRate{Metal: Silver, RatePaiseG: 9_000})
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
	}
}
