// Command api runs the HTTP API. "api migrate" applies database migrations and exits.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/redis/go-redis/v9"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := newLogger(cfg)
	if cfg.Version != "" {
		server.Version = cfg.Version
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(args) > 0 && args[0] == "migrate" {
		return migrate(ctx, cfg, log)
	}

	pool, err := db.Connect(ctx, cfg.DatabaseURL, cfg.DatabaseRole)
	if err != nil {
		return err
	}
	defer pool.Close()

	deps := server.Deps{Logger: log, DB: pool}
	resolver := &tenancy.Resolver{Store: tenancy.PGStore{Pool: pool}, TTL: cfg.TenantCacheTTL, Logger: log}
	if cfg.RedisURL != "" {
		opts, err := redis.ParseURL(cfg.RedisURL)
		if err != nil {
			return fmt.Errorf("REDIS_URL: %w", err)
		}
		rc := redis.NewClient(opts)
		defer rc.Close()
		resolver.Cache = tenancy.RedisCache{Client: rc}
		deps.Redis = redisPinger{rc}
	}
	deps.Resolver = resolver

	deps.TLSAskToken = cfg.TLSAskToken
	if cfg.AuthSecret != "" {
		// The log sender is a stand-in until a real delivery provider replaces it.
		svc, err := auth.NewService(pool, auth.LogSender{Log: log}, auth.Config{Secret: []byte(cfg.AuthSecret)}, log)
		if err != nil {
			return err
		}
		deps.Auth = svc
	} else {
		log.Warn("AUTH_SECRET is not set: authentication routes are disabled")
	}
	app, err := server.New(deps)
	if err != nil {
		return err
	}
	errc := make(chan error, 1)
	go func() { errc <- app.Listen(cfg.HTTPAddr, serverListenConfig()) }()
	log.Info("api listening", "addr", cfg.HTTPAddr, "version", server.Version)

	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	if err := app.ShutdownWithContext(sctx); err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}

func migrate(ctx context.Context, cfg config.Config, log *slog.Logger) error {
	pool, err := db.Connect(ctx, cfg.DatabaseURL, "")
	if err != nil {
		return err
	}
	defer pool.Close()
	done, err := db.Migrate(ctx, pool, os.DirFS(cfg.MigrationsDir))
	if err != nil {
		return err
	}
	log.Info("migrations applied", "count", len(done), "versions", done)
	return nil
}

func newLogger(cfg config.Config) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	if cfg.LogJSON {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, opts))
}

type redisPinger struct{ c *redis.Client }

func (p redisPinger) Ping(ctx context.Context) error { return p.c.Ping(ctx).Err() }
