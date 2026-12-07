// Package eventstest builds the event machinery for tests: a Redis (the real one when TEST_REDIS_URL is set, an
// in-memory one otherwise), the bus, the dispatcher and a consumer with short timings. It is imported only by tests.
package eventstest

import (
	"context"
	"io"
	"log/slog"
	"net"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notifydelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/otpdelivery"
)

// RedisURL is the Redis the tests use: TEST_REDIS_URL, or an in-memory server started for this test.
// REQUIRE_TEST_DB makes a missing TEST_REDIS_URL a failure, so CI never falls back silently.
func RedisURL(t testing.TB) (url string, real bool) {
	t.Helper()
	if u := os.Getenv("TEST_REDIS_URL"); u != "" {
		return u, true
	}
	if os.Getenv("REQUIRE_TEST_DB") != "" {
		t.Fatal("TEST_REDIS_URL is not set")
	}
	m := miniredis.RunT(t)
	return "redis://" + m.Addr(), false
}

// World is one set of event parts that share a Redis key prefix, so tests do not see each other's messages.
type World struct {
	Redis      *redis.Client
	Prefix     string
	Queue      events.RedisQueue
	Bus        *events.Bus
	Store      otpdelivery.Store
	Dispatcher *otpdelivery.Dispatcher
	// Notifier queues customer messages (receipts and the like).
	Notifier *notifydelivery.Notifier
	Consumer   *events.Consumer
	Admin      *pgxpool.Pool

	quiet bool
}

// Quiet is a logger that prints nothing.
var Quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// New builds a world on the given database. sender receives every delivered code. When it is also a notify.Provider
// it receives the customer messages (receipts) as well.
func New(t testing.TB, pool *db.Pool, admin *pgxpool.Pool, sender notify.Sender) *World {
	t.Helper()
	url, _ := RedisURL(t)
	return NewOn(t, url, pool, admin, sender)
}

// NewOn is New with an explicit Redis address, for tests that put a proxy in front of Redis.
func NewOn(t testing.TB, url string, pool *db.Pool, admin *pgxpool.Pool, sender notify.Sender) *World {
	t.Helper()
	opts, err := redis.ParseURL(url)
	if err != nil {
		t.Fatalf("redis url: %v", err)
	}
	rc := redis.NewClient(opts)
	t.Cleanup(func() { _ = rc.Close() })
	prefix := "t" + uuid.NewString()[:8] + ":"
	w := &World{Redis: rc, Prefix: prefix, Admin: admin}
	w.Queue = events.RedisQueue{Client: rc, Key: prefix + "events:queue"}
	w.Bus = &events.Bus{Queue: w.Queue, Log: Quiet, Timeout: 500 * time.Millisecond}
	w.Store = otpdelivery.Store{Client: rc, Prefix: prefix}
	w.Dispatcher = &otpdelivery.Dispatcher{Store: w.Store, Bus: w.Bus}
	w.Consumer = &events.Consumer{
		DB: pool, Queue: w.Queue, Log: Quiet,
		MaxAttempts:  3,
		Backoff:      func(int) time.Duration { return 5 * time.Millisecond },
		RecoverAfter: time.Nanosecond,
		Lease:        30 * time.Second,
	}
	otpdelivery.Register(w.Consumer, sender, w.Store, pool, Quiet)
	w.Notifier = &notifydelivery.Notifier{Bus: w.Bus}
	// A sender that is also a provider (the recorder) carries the customer messages too.
	if p, ok := sender.(notify.Provider); ok {
		notifydelivery.Register(w.Consumer, &notifydelivery.Handler{DB: pool, Providers: []notify.Provider{p}, Log: Quiet})
	}
	return w
}

// Open counts events that are neither processed nor failed.
func (w *World) Open(t testing.TB) int {
	t.Helper()
	var n int
	if err := w.Admin.QueryRow(context.Background(),
		`SELECT count(*) FROM events WHERE processed_at IS NULL AND failed_at IS NULL`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Settle runs the consumer until every event is processed or failed, the way the running consumer and the recovery
// job would, only without waiting for their timers. It fails the test if that takes more than ten seconds.
func (w *World) Settle(t testing.TB) {
	t.Helper()
	ctx := context.Background()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := w.Consumer.Drain(ctx); err != nil {
			t.Fatalf("drain: %v", err)
		}
		if w.Open(t) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d events are still open after 10s", w.Open(t))
		}
		time.Sleep(10 * time.Millisecond)
		if _, err := w.Consumer.Recover(ctx); err != nil {
			t.Fatalf("recover: %v", err)
		}
	}
}

// Proxy is a TCP forwarder that can be switched off, to look like a Redis that goes down and comes back.
type Proxy struct {
	Addr string

	target string
	mu     sync.Mutex
	ln     net.Listener
	conns  map[net.Conn]struct{}
	t      testing.TB
}

// NewProxy listens on a free local port and forwards to target (host:port).
func NewProxy(t testing.TB, target string) *Proxy {
	t.Helper()
	p := &Proxy{target: target, conns: map[net.Conn]struct{}{}, t: t}
	p.listen("127.0.0.1:0")
	t.Cleanup(p.Down)
	return p
}

func (p *Proxy) listen(addr string) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		p.t.Fatalf("proxy listen: %v", err)
	}
	p.mu.Lock()
	p.ln = ln
	p.Addr = ln.Addr().String()
	p.mu.Unlock()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			up, err := net.Dial("tcp", p.target)
			if err != nil {
				_ = c.Close()
				continue
			}
			p.mu.Lock()
			p.conns[c], p.conns[up] = struct{}{}, struct{}{}
			p.mu.Unlock()
			go func() { _, _ = io.Copy(up, c); _ = up.Close(); _ = c.Close() }()
			go func() { _, _ = io.Copy(c, up); _ = c.Close(); _ = up.Close() }()
		}
	}()
}

// Down closes the listener and every open connection.
func (p *Proxy) Down() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.ln != nil {
		_ = p.ln.Close()
		p.ln = nil
	}
	for c := range p.conns {
		_ = c.Close()
	}
	p.conns = map[net.Conn]struct{}{}
}

// Up listens again on the same address.
func (p *Proxy) Up() {
	p.mu.Lock()
	addr, running := p.Addr, p.ln != nil
	p.mu.Unlock()
	if !running {
		p.listen(addr)
	}
}
