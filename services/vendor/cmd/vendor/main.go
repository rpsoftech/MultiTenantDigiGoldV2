// Command vendor runs the vendor platform: rate publishing, signed order API, settlements and the operator panel.
package main

import (
	"context"
	"fmt"
	"github.com/gofiber/fiber/v3"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/services/vendorsvc/internal/vendorapp"
)

var version = "dev"

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	cfg, err := vendorapp.LoadConfig(os.Getenv)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := vendorapp.Connect(ctx, cfg.DatabaseURL, cfg.DatabaseRole)
	if err != nil {
		return err
	}
	defer pool.Close()
	box, _ := vendorapp.NewSecretBox(cfg.SecretKey) // checked by LoadConfig
	svc := &vendorapp.Service{Store: vendorapp.NewStore(pool), Box: box, RateMaxAge: cfg.RateMaxAge}
	if cfg.RatesURL != "" {
		svc.Forwarder = vendorapp.HTTPForwarder{URL: cfg.RatesURL, Token: cfg.RatesToken}
	}

	api := &vendorapp.API{Svc: svc, Window: cfg.ReplayWindow, Log: log, Pinger: svc.Store}
	var op *vendorapp.Operator
	if cfg.OperatorPassword != "" {
		op = &vendorapp.Operator{Svc: svc, User: cfg.OperatorUser, Password: cfg.OperatorPassword, Log: log}
	} else {
		log.Warn("VENDOR_OPERATOR_PASSWORD is empty: the operator panel is off")
	}
	app := vendorapp.NewApp(api, op, log)
	errc := make(chan error, 1)
	go func() {
		errc <- app.Listen(cfg.HTTPAddr, fiber.ListenConfig{DisableStartupMessage: true})
	}()
	log.Info("vendor listening", "addr", cfg.HTTPAddr, "version", version)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	return app.ShutdownWithTimeout(10 * time.Second)
}
