// Command rates runs the rate service: vendor rate ingestion, Redis cache and per-tenant Socket.IO rooms.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/redis/go-redis/v9"
	"github.com/rpsoftech/multitenantdigigoldv2/services/rates/internal/rates"
)

var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func env(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}

func run() error {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	dbURL, redisURL := os.Getenv("DATABASE_URL"), os.Getenv("REDIS_URL")
	if dbURL == "" || redisURL == "" {
		return errors.New("DATABASE_URL and REDIS_URL are required")
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	ropts, err := redis.ParseURL(redisURL)
	if err != nil {
		return fmt.Errorf("REDIS_URL: %w", err)
	}
	rc := redis.NewClient(ropts)
	defer rc.Close()
	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer pool.Close()

	cal := rates.DefaultCalendar()
	if h, err := rates.ParseHolidays(os.Getenv("MARKET_HOLIDAYS")); err != nil {
		return err
	} else {
		cal.Holidays = h
	}
	maxAge, err := parseMaxAge(env("RATE_MAX_AGE_SECONDS", "30"))
	if err != nil {
		return err
	}
	trustProxy, err := parseBool("TRUST_PROXY", os.Getenv("TRUST_PROXY"))
	if err != nil {
		return err
	}

	store := rates.RedisStore{Client: rc}
	dir := &rates.PGDirectory{Pool: pool}
	hub := rates.NewHub(&rates.Hub{Tenants: dir, Pricer: dir, Store: store, Cal: cal, MaxAge: maxAge, TrustProxy: trustProxy, Log: log})
	defer hub.Close()
	go hub.Run(ctx, 5*time.Second)

	ing := &rates.Ingestor{Store: store, Cal: cal, Pub: hub}
	srv := &http.Server{
		Addr:              env("HTTP_ADDR", ":8081"),
		Handler:           rates.HTTP{Ingestor: ing, Hub: hub, IngestToken: os.Getenv("RATES_INGEST_TOKEN"), Redis: pinger{rc}}.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("rates listening", "addr", srv.Addr, "version", version)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(sctx)
}

type pinger struct{ c *redis.Client }

func (p pinger) Ping(ctx context.Context) error { return p.c.Ping(ctx).Err() }

// parseMaxAge reads RATE_MAX_AGE_SECONDS. A bad value stops the service: a silent default would hide a typo that
// changes when rates count as stale.
func parseMaxAge(v string) (time.Duration, error) {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil || n <= 0 {
		return 0, fmt.Errorf("RATE_MAX_AGE_SECONDS: want a positive whole number of seconds, got %q", v)
	}
	return time.Duration(n) * time.Second, nil
}

// parseBool reads an optional boolean setting. Empty means false.
func parseBool(name, v string) (bool, error) {
	if strings.TrimSpace(v) == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(strings.TrimSpace(v))
	if err != nil {
		return false, fmt.Errorf("%s: want true or false, got %q", name, v)
	}
	return b, nil
}
