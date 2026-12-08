package whatsappgateway

import (
	"context"
	"crypto/sha256"
	"log/slog"
	"sync"
	"time"
)

// requestsPerSecond is the gateway's limit per token.
const requestsPerSecond = 3

// gate holds what every sender with the same token must share: the rate limit and the health of the session.
// Tenants that use the platform's default gateway all end up on one gate.
type gate struct {
	mu sync.Mutex
	// slots holds the send times of the last requestsPerSecond requests, oldest first. A new request may go one
	// second after the oldest of them, so no window of one second holds more than requestsPerSecond requests.
	slots [requestsPerSecond]time.Time

	down    bool
	retryAt time.Time // while down: when one probe request may go
	probing bool
	nowFn   func() time.Time
}

var (
	gatesMu sync.Mutex
	gates   = map[[32]byte]*gate{}
)

// gateFor returns the gate of the token. The token itself is not kept as a key.
func gateFor(token string) *gate {
	k := sha256.Sum256([]byte(token))
	gatesMu.Lock()
	defer gatesMu.Unlock()
	g, ok := gates[k]
	if !ok {
		g = &gate{nowFn: time.Now}
		gates[k] = g
	}
	return g
}

// wait blocks until the request may go, or the context ends.
func (g *gate) wait(ctx context.Context) error {
	g.mu.Lock()
	now := g.nowFn()
	at := g.slots[0].Add(time.Second)
	if at.Before(now) {
		at = now
	}
	copy(g.slots[:], g.slots[1:])
	g.slots[requestsPerSecond-1] = at
	g.mu.Unlock()
	return sleep(ctx, at.Sub(now))
}

func (g *gate) healthy() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return !g.down
}

// admit says whether a message may go to the gateway. While the session is down only one probe goes, once the
// retry time has come; the rest fail over at once and cost no request. probe is true for that one request, and
// only its owner may call release.
func (g *gate) admit() (ok, probe bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.down {
		return true, false
	}
	if g.probing || g.nowFn().Before(g.retryAt) {
		return false, false
	}
	g.probing = true
	return true, true
}

func (g *gate) markDown(probeAfter time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.down, g.probing = true, false
	g.retryAt = g.nowFn().Add(probeAfter)
}

func (g *gate) markUp(log *slog.Logger) {
	g.mu.Lock()
	was := g.down
	g.down, g.probing = false, false
	g.mu.Unlock()
	if was {
		log.Info("whatsapp gateway session is back", "provider", Name)
	}
}

// release ends a probe whose answer said nothing about the session (or that never got an answer). It is a no-op
// when markUp or markDown already ended the probe.
func (g *gate) release() {
	g.mu.Lock()
	g.probing = false
	g.mu.Unlock()
}
