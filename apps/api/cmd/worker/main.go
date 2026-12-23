// Command worker runs the background side of the platform: the event consumer (one time codes, customer
// messages), the outbox recovery job and the SIP scheduler. It serves only /healthz and /readyz, on WORKER_HTTP_ADDR.
// The API does not need it to answer requests; events wait in the database until a worker runs.
package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/wiring"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	log := wiring.NewLogger(cfg)
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	core, err := wiring.Open(ctx, cfg, log, "digigold-worker")
	if err != nil {
		return err
	}
	defer core.Close()
	w, err := core.NewWorker()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", cfg.WorkerAddr)
	if err != nil {
		return err
	}
	return core.Serve(ctx, w, ln)
}
