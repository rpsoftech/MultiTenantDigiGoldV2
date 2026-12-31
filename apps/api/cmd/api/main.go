// Command api runs the HTTP API. It does not consume events or run jobs: the worker (cmd/worker) does. "api migrate" applies database migrations and exits. "api create-tenant" creates a tenant with its domain and owner and exits. "api create-superadmin" creates a platform account and exits.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/wiring"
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
	log := wiring.NewLogger(cfg)
	if cfg.Version != "" {
		server.Version = cfg.Version
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if len(args) > 0 {
		switch args[0] {
		case "migrate":
			return migrate(ctx, cfg, log)
		case "create-tenant":
			return createTenant(ctx, cfg, args[1:], os.Stdin, os.Stdout, os.Stderr)
		case "create-superadmin":
			return createSuperAdmin(ctx, cfg, args[1:], os.Stdin, os.Stdout, os.Stderr)
		}
		// A mistyped command must not start a server.
		return fmt.Errorf("unknown command %q: run without arguments, or with migrate, create-tenant or create-superadmin", args[0])
	}

	core, err := wiring.Open(ctx, cfg, log, "digigold-api")
	if err != nil {
		return err
	}
	defer core.Close()
	log = core.Log
	deps, err := core.APIDeps()
	if err != nil {
		return err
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
