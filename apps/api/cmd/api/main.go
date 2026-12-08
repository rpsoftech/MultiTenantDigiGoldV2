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
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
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
	var rc *redis.Client
	resolver := &tenancy.Resolver{Store: tenancy.PGStore{Pool: pool}, TTL: cfg.TenantCacheTTL, Logger: log}
	if cfg.RedisURL != "" {
		opts, err := redis.ParseURL(cfg.RedisURL)
		if err != nil {
			return fmt.Errorf("REDIS_URL: %w", err)
		}
		rc = redis.NewClient(opts)
		defer rc.Close()
		resolver.Cache = tenancy.RedisCache{Client: rc}
		deps.Redis = redisPinger{rc}
	}
	deps.Resolver = resolver
	deps.Pricing = newPricing(pool, rc)

	var consumerDone chan struct{}
	deps.TLSAskToken = cfg.TLSAskToken
	deps.TrustedProxies = cfg.TrustedProxies
	if cfg.AuthSecret != "" {
		np, err := newNotifyParts(cfg, log)
		if err != nil {
			return err
		}
		sender, err := newOTPSender(cfg, np, log)
		if err != nil {
			return err
		}
		if rc == nil {
			return errors.New("AUTH_SECRET is set but REDIS_URL is not: one time codes are held in Redis until they are delivered")
		}
		ev := newEventParts(pool, rc, sender, np, log)
		svc, err := auth.NewService(pool, ev.Dispatcher, auth.Config{Secret: []byte(cfg.AuthSecret)}, log)
		if err != nil {
			return err
		}
		deps.Auth = svc
		deps.Notifications = ev.Ingestor
		if err := wireLedgerFlows(&deps, cfg, pool, deps.Pricing, ev, log); err != nil {
			return err
		}
		if err := wireKYC(&deps, cfg, pool, ev, log); err != nil {
			return err
		}
		// The consumer runs in this process. The same Consumer can run in a separate worker later.
		consumerDone = make(chan struct{})
		go func() {
			defer close(consumerDone)
			_ = ev.Consumer.Run(ctx)
		}()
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
	if consumerDone != nil { // ctx is done, so the consumer is finishing the events it holds
		select {
		case <-consumerDone:
		case <-sctx.Done():
		}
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

// newOTPSender picks the code delivery. The log sender prints codes, so it needs an explicit OTP_SENDER=log
// and is refused in production. Until a real provider exists, production cannot enable authentication.
func newOTPSender(cfg config.Config, np notifyParts, log *slog.Logger) (notify.Sender, error) {
	switch cfg.OTPSender {
	case "log":
		if cfg.Env == "production" {
			return nil, errors.New("OTP_SENDER=log is not allowed when APP_ENV=production")
		}
		log.Warn("OTP_SENDER=log: one time codes are written to the log, for local and staging use only")
		return notify.LogSender{Log: log}, nil
	case "provider":
		if np.WhatsApp == nil {
			return nil, errors.New("OTP_SENDER=provider needs NOTIFY_WHATSAPP_PROVIDER")
		}
		ps := notify.ProviderSender{Provider: np.WhatsApp}
		if np.WhatsAppFallback != nil {
			ps.Fallbacks = []notify.Provider{np.WhatsAppFallback}
		}
		return ps, nil
	case "":
		return nil, errors.New("AUTH_SECRET is set but OTP_SENDER is not: configure a sender (OTP_SENDER=log for local use, or provider)")
	}
	return nil, fmt.Errorf("OTP_SENDER %q is not supported", cfg.OTPSender)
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
