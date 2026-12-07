// Command vendor runs the vendor platform: rate publishing, signed order API, settlements and the operator panel.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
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
	mux := http.NewServeMux()
	mux.Handle("/", api.Handler())
	if cfg.OperatorPassword != "" {
		op := &vendorapp.Operator{Svc: svc, User: cfg.OperatorUser, Password: cfg.OperatorPassword, Log: log}
		mux.Handle("/operator", op.Handler())
		mux.Handle("/operator/", op.Handler())
	} else {
		log.Warn("VENDOR_OPERATOR_PASSWORD is empty: the operator panel is off")
	}
	srv := &http.Server{Addr: cfg.HTTPAddr, Handler: mux, ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("vendor listening", "addr", srv.Addr, "version", version)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(sctx)
}
