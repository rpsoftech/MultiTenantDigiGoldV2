package wiring

import (
	"context"
	"errors"
	"fmt"
	"net"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gofiber/fiber/v3"
)

// Serve runs the worker until ctx ends: the event consumer with its recovery job, the SIP scheduler when there is
// one, the change log jobs, and a small HTTP server on ln with /healthz and /readyz. It then shuts down in order: the jobs stop taking
// work and get Cfg.ShutdownTimeout to finish what they hold, then the HTTP server closes within what is left of the
// same budget. A clean stop returns nil.
func (c *Core) Serve(ctx context.Context, w *Worker, ln net.Listener) error {
	var running atomic.Int32
	var wg sync.WaitGroup
	start := func(name string, f func()) {
		running.Add(1)
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer running.Add(-1)
			// A panic in a job is logged and the job counts as stopped, so /readyz says so. It does not take the
			// process down: the other jobs and the health server keep running.
			defer func() {
				if r := recover(); r != nil {
					c.Log.Error("ALERT worker job panicked", "job", name, "panic", r, "stack", string(debug.Stack()))
				}
			}()
			f()
			if ctx.Err() == nil {
				c.Log.Error("worker job stopped before shutdown", "job", name)
			}
		}()
	}
	start("events", func() { _ = w.Consumer.Run(ctx) })
	jobs := int32(1)
	if w.SIP != nil {
		start("sip", func() { w.SIP.Run(ctx, time.Minute) })
		jobs++
	}
	if w.VendorBuys != nil {
		start("vendor.orders", func() { w.VendorBuys.Run(ctx, 2*time.Second) })
		jobs++
	}
	if w.Partitions != nil {
		start("changelog.partitions", func() { w.Partitions.Run(ctx, 24*time.Hour) })
		jobs++
	}
	if w.Shipper != nil {
		start("changelog.ship", func() { w.Shipper.Run(ctx, time.Minute) })
		jobs++
	}
	if w.Fraud != nil {
		start("fraud.scan", func() { w.Fraud.Run(ctx, 5*time.Minute) })
		jobs++
	}

	if w.Recon != nil {
		start("recon.daily", func() { w.Recon.Run(ctx, time.Hour) })
		jobs++
	}

	if w.Backup != nil {
		start("backup.run", func() { w.Backup.RunLoop(ctx, 10*time.Minute) })
		jobs++
	}
	if w.Exports != nil {
		start("export.run", func() { w.Exports.RunExports(ctx, 15*time.Minute) })
		jobs++
	}

	// health is what /readyz reports and what the worker heartbeat depends on.
	health := func(ctx context.Context) (fiber.Map, bool) {
		pctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		checks := fiber.Map{}
		ok := true
		check := func(name string, err error) {
			if err != nil {
				checks[name], ok = "down", false
			} else {
				checks[name] = "up"
			}
		}
		check("database", c.Pool.Ping(pctx))
		if c.Redis == nil {
			check("redis", errors.New("no redis"))
		} else {
			check("redis", c.Redis.Ping(pctx).Err())
		}
		if running.Load() < jobs {
			checks["jobs"], ok = "stopped", false
		} else {
			checks["jobs"] = "running"
		}
		return checks, ok
	}

	// The heartbeat is not counted as a job: it must not make up for one that stopped.
	if beat := newHeartbeat(c.Cfg.Heartbeat.WorkerURL, "worker", c.Log); beat != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			beatWhile(ctx, workerBeatEvery, func(ctx context.Context) bool { _, ok := health(ctx); return ok }, beat)
		}()
	}
	if c.Cfg.Heartbeat.BackupURL != "" && w.Backup == nil {
		c.Log.Warn("HEARTBEAT_BACKUP_URL is set but database backups are off: no heartbeat will be sent")
	}
	if c.Cfg.Heartbeat.ExportURL != "" && w.Exports == nil {
		c.Log.Warn("HEARTBEAT_EXPORT_URL is set but tenant exports are off: no heartbeat will be sent")
	}

	app := fiber.New(fiber.Config{ErrorHandler: func(fc fiber.Ctx, _ error) error {
		return fc.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"status": "error"})
	}})
	app.Get("/healthz", func(fc fiber.Ctx) error { return fc.JSON(fiber.Map{"status": "ok"}) })
	app.Get("/readyz", func(fc fiber.Ctx) error {
		checks, ok := health(fc.Context())
		status, label := fiber.StatusOK, "ready"
		if !ok {
			status, label = fiber.StatusServiceUnavailable, "not_ready"
		}
		return fc.Status(status).JSON(fiber.Map{"status": label, "checks": checks})
	})

	errc := make(chan error, 1)
	go func() { errc <- app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	c.Log.Info("worker running", "addr", ln.Addr().String(), "sip", w.SIP != nil)

	var serveErr error
	select {
	case serveErr = <-errc:
	case <-ctx.Done():
	}
	c.Log.Info("worker shutting down")

	// One budget for the whole stop. The jobs already saw ctx end.
	sctx, cancel := context.WithTimeout(context.Background(), c.Cfg.ShutdownTimeout)
	defer cancel()
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-sctx.Done():
		c.Log.Error("worker jobs did not finish in time; open events are recovered by the next consumer")
	}
	// When stuck jobs used the whole budget, the health server still gets a short time of its own to close.
	hctx := sctx
	if sctx.Err() != nil {
		var hcancel context.CancelFunc
		hctx, hcancel = context.WithTimeout(context.Background(), 2*time.Second)
		defer hcancel()
	}
	if err := app.ShutdownWithContext(hctx); err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
		return fmt.Errorf("shutdown: %w", err)
	}
	if serveErr != nil && ctx.Err() == nil {
		return serveErr
	}
	return nil
}
