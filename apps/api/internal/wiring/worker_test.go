package wiring_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/eventstest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sip"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/wiring"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// env is one throwaway database and one Redis database that only these tests use.
type env struct {
	db  *testutil.DB
	cfg config.Config
	rc  string
}

func newEnv(t *testing.T) env {
	t.Helper()
	d := testutil.NewDB(t)
	url, real := eventstest.RedisURL(t)
	if real {
		// A Redis database of its own, so no other package shares the default queue key.
		// Set the path instead of appending: the URL may already end in a db number.
		u, err := neturl.Parse(url)
		if err != nil {
			t.Fatal(err)
		}
		u.Path = "/9"
		url = u.String()
	}
	cfg := config.Config{
		DatabaseURL: d.URL, DatabaseRole: "digigold_app", RedisURL: url,
		AuthSecret: "0123456789abcdef0123456789abcdef", OTPSender: "log", Env: "development",
		ShutdownTimeout: 5 * time.Second, TenantCacheTTL: time.Minute,
	}
	return env{db: d, cfg: cfg, rc: url}
}

func (e env) open(t *testing.T) *wiring.Core {
	t.Helper()
	c, err := wiring.Open(context.Background(), e.cfg, quiet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	if err := c.Redis.FlushDB(context.Background()).Err(); err != nil {
		t.Fatal(err)
	}
	return c
}

// serve starts the worker and returns its base URL and a stop function that reports what Serve returned.
func serve(t *testing.T, c *wiring.Core, w *wiring.Worker) (base string, stop func() error) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- c.Serve(ctx, w, ln) }()
	var once atomic.Bool
	stop = func() error {
		if once.Swap(true) {
			return nil
		}
		cancel()
		select {
		case err := <-done:
			return err
		case <-time.After(10 * time.Second):
			t.Error("worker did not stop")
			return nil
		}
	}
	t.Cleanup(func() { _ = stop() })
	return "http://" + ln.Addr().String(), stop
}

func get(t *testing.T, url string) (int, map[string]any) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		resp, err := http.Get(url)
		if err == nil {
			defer resp.Body.Close()
			var m map[string]any
			_ = json.NewDecoder(resp.Body).Decode(&m)
			return resp.StatusCode, m
		}
		if time.Now().After(deadline) {
			t.Fatalf("get %s: %v", url, err)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func eventState(t *testing.T, e env, uuid string) (processed bool) {
	t.Helper()
	if err := e.db.Admin.QueryRow(context.Background(),
		`SELECT processed_at IS NOT NULL FROM events WHERE uuid = $1`, uuid).Scan(&processed); err != nil {
		t.Fatal(err)
	}
	return processed
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// With no API process at all, a worker started later drains the events that were already saved and published.
func TestWorkerDrainsEventsWithTheAPIDown(t *testing.T) {
	e := newEnv(t)
	tn := e.db.SeedTenant(t, "A", "a.test", "active")
	c := e.open(t)

	var handled atomic.Int32
	w, err := c.NewWorker()
	if err != nil {
		t.Fatal(err)
	}
	w.Consumer.Handle("test.worker.ping", events.Handler{Run: func(context.Context, events.Event) error {
		handled.Add(1)
		return nil
	}})

	// Saved and published by "a process that is gone": a plain transaction and the queue, no worker, no API.
	bus := &events.Bus{Queue: events.RedisQueue{Client: c.Redis}, Log: quiet}
	var refs []events.Ref
	for i := 0; i < 3; i++ {
		var ref events.Ref
		err := c.Pool.WithTenantTx(db.WithTenantID(context.Background(), tn.ID), func(ctx context.Context, tx pgx.Tx) error {
			var err error
			ref, err = events.Save(ctx, tx, tn.ID, "test.worker.ping", map[string]any{"n": i})
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		refs = append(refs, ref)
	}
	if err := bus.Publish(context.Background(), refs...); err != nil {
		t.Fatal(err)
	}
	for _, r := range refs {
		if eventState(t, e, r.UUID) {
			t.Fatal("processed before any worker ran")
		}
	}

	base, stop := serve(t, c, w)
	waitFor(t, "events processed", func() bool {
		for _, r := range refs {
			if !eventState(t, e, r.UUID) {
				return false
			}
		}
		return true
	})
	if handled.Load() != 3 {
		t.Fatalf("handled %d", handled.Load())
	}
	if code, _ := get(t, base+"/healthz"); code != 200 {
		t.Fatalf("healthz %d", code)
	}
	if err := stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
}

// The API answers, and saves the event a request causes, while no worker runs. The event waits and a worker that
// starts afterwards delivers it.
func TestAPIServesWithTheWorkerDown(t *testing.T) {
	e := newEnv(t)
	e.db.SeedTenant(t, "A", "a.test", "active")
	c := e.open(t)
	deps, err := c.APIDeps()
	if err != nil {
		t.Fatal(err)
	}
	// A hold works both ways: the request asks the check, and the owner's decision reaches the request.
	if deps.Withdrawal == nil || deps.Withdrawal.Risk == nil || deps.Fraud.Requests == nil {
		t.Fatal("withdrawals and the fraud review are not wired to each other")
	}
	app, err := server.New(deps)
	if err != nil {
		t.Fatal(err)
	}

	call := func(method, path, body string) *http.Response {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Host = "a.test"
		req.Header.Set("Content-Type", "application/json")
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
		if err != nil {
			t.Fatal(err)
		}
		return resp
	}
	if r := call("GET", "/readyz", ""); r.StatusCode != 200 {
		t.Fatalf("readyz %d", r.StatusCode)
	}
	r := call("POST", "/v1/auth/customer/otp/request", `{"phone":"9876543210"}`)
	if r.StatusCode != 202 {
		t.Fatalf("otp request %d", r.StatusCode)
	}
	var uuid string
	if err := e.db.Admin.QueryRow(context.Background(),
		`SELECT uuid FROM events WHERE processed_at IS NULL`).Scan(&uuid); err != nil {
		t.Fatalf("no open event after the request: %v", err)
	}
	time.Sleep(200 * time.Millisecond)
	if eventState(t, e, uuid) {
		t.Fatal("the API consumed the event itself")
	}

	w, err := c.NewWorker()
	if err != nil {
		t.Fatal(err)
	}
	serve(t, c, w)
	waitFor(t, "otp event delivered by the worker", func() bool { return eventState(t, e, uuid) })
}

func TestWorkerHealthAndGracefulShutdown(t *testing.T) {
	e := newEnv(t)
	c := e.open(t)
	w, err := c.NewWorker()
	if err != nil {
		t.Fatal(err)
	}
	base, stop := serve(t, c, w)
	if code, b := get(t, base+"/healthz"); code != 200 || b["status"] != "ok" {
		t.Fatalf("healthz %d %v", code, b)
	}
	if code, b := get(t, base+"/readyz"); code != 200 || b["status"] != "ready" {
		t.Fatalf("readyz %d %v", code, b)
	}

	start := time.Now()
	if err := stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("shutdown took %v", time.Since(start))
	}
	if _, err := http.Get(base + "/healthz"); err == nil {
		t.Fatal("health server still answers after shutdown")
	}
}

// A handler that is still running when the worker stops is cut off: the stop is bounded by ShutdownTimeout, and the
// event is left open for the recovery job of the next consumer.
func TestWorkerShutdownIsBounded(t *testing.T) {
	e := newEnv(t)
	e.cfg.ShutdownTimeout = 500 * time.Millisecond
	tn := e.db.SeedTenant(t, "A", "a.test", "active")
	c := e.open(t)
	w, err := c.NewWorker()
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	w.Consumer.Handle("test.worker.stuck", events.Handler{Run: func(ctx context.Context, _ events.Event) error {
		close(started)
		time.Sleep(3 * time.Second) // ignores ctx on purpose
		return nil
	}})
	var ref events.Ref
	if err := c.Pool.WithTenantTx(db.WithTenantID(context.Background(), tn.ID), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		ref, err = events.Save(ctx, tx, tn.ID, "test.worker.stuck", map[string]any{})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	_ = (&events.Bus{Queue: events.RedisQueue{Client: c.Redis}, Log: quiet}).Publish(context.Background(), ref)
	base, stop := serve(t, c, w)
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("handler did not start")
	}
	start := time.Now()
	if err := stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("shutdown not bounded: %v", d)
	}
	// The stuck job used the whole budget, and the health server still closed.
	if _, err := http.Get(base + "/healthz"); err == nil {
		t.Fatal("health server still answers after a shutdown with a stuck job")
	}
}

func TestWorkerNeedsRedis(t *testing.T) {
	e := newEnv(t)
	e.cfg.RedisURL = ""
	c := e.openNoFlush(t)
	if _, err := c.NewWorker(); err == nil {
		t.Fatal("worker built without Redis")
	}
}

func TestWorkerSIPProviderRules(t *testing.T) {
	e := newEnv(t)
	for name, tc := range map[string]struct {
		provider, env    string
		wantErr, wantSIP bool
	}{
		"off":              {"", "development", false, false},
		"fake in staging":  {"fake", "staging", false, true},
		"fake production":  {"fake", "production", true, false},
		"unknown provider": {"nope", "development", true, false},
	} {
		e.cfg.SIPProvider, e.cfg.Env = tc.provider, tc.env
		c := e.open(t)
		w, err := c.NewWorker()
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: err = %v", name, err)
			continue
		}
		if err == nil && (w.SIP != nil) != tc.wantSIP {
			t.Errorf("%s: SIP = %v", name, w.SIP)
		}
	}
}

func (e env) openNoFlush(t *testing.T) *wiring.Core {
	t.Helper()
	c, err := wiring.Open(context.Background(), e.cfg, quiet)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func TestWorkerWithoutOTPSenderStillBuilds(t *testing.T) {
	e := newEnv(t)
	e.cfg.OTPSender = ""
	c := e.open(t)
	if _, err := c.NewWorker(); err != nil {
		t.Fatalf("worker refused to start without OTP_SENDER: %v", err)
	}
}

func TestWorkerRefusesUnsafeOTPSender(t *testing.T) {
	e := newEnv(t)
	e.cfg.Env, e.cfg.OTPSender = "production", ""
	e.cfg.OTPSender = "log"
	c := e.open(t)
	if _, err := c.NewWorker(); err == nil {
		t.Fatal("log sender accepted in production")
	}
}

// The API and the worker must use the same prefix: the second process with another one refuses to start.
func TestProcessesMustShareTheRedisPrefix(t *testing.T) {
	e := newEnv(t)
	e.cfg.EventsPrefix = "stg:"
	first := e.open(t)
	_ = first
	// open flushes the database after connecting, so record the prefix again the way the first process did.
	other, err := wiring.Open(context.Background(), e.cfg, quiet)
	if err != nil {
		t.Fatalf("same prefix refused: %v", err)
	}
	other.Close()

	e.cfg.EventsPrefix = "prod:"
	if c, err := wiring.Open(context.Background(), e.cfg, quiet); err == nil {
		c.Close()
		t.Fatal("a process with another prefix started")
	} else if !strings.Contains(err.Error(), "EVENTS_REDIS_PREFIX") {
		t.Fatalf("unhelpful error: %v", err)
	}
}

// With a prefix set, what the API side publishes is what the worker consumes.
func TestPrefixedQueueReachesTheWorker(t *testing.T) {
	e := newEnv(t)
	e.cfg.EventsPrefix = "stg:"
	tn := e.db.SeedTenant(t, "A", "a.test", "active")
	c := e.open(t)
	w, err := c.NewWorker()
	if err != nil {
		t.Fatal(err)
	}
	w.Consumer.Handle("test.worker.prefixed", events.Handler{Run: func(context.Context, events.Event) error { return nil }})
	var ref events.Ref
	if err := c.Pool.WithTenantTx(db.WithTenantID(context.Background(), tn.ID), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		ref, err = events.Save(ctx, tx, tn.ID, "test.worker.prefixed", map[string]any{})
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if err := (&events.Bus{Queue: events.RedisQueue{Client: c.Redis, Key: "stg:events:queue"}, Log: quiet}).Publish(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	serve(t, c, w)
	waitFor(t, "event consumed from the prefixed queue", func() bool { return eventState(t, e, ref.UUID) })
}

func TestWorkerListsEveryJobItRuns(t *testing.T) {
	e := newEnv(t)
	c := e.open(t)
	w, err := c.NewWorker()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(w.Jobs(), ","); got != "events.consume,events.recover,vendor.orders,changelog.partitions,fraud.scan" {
		t.Fatalf("jobs %s", got)
	}
	if w.Fraud.Requests == nil {
		t.Fatal("fraud.scan cannot close held requests nobody decided")
	}
	e.cfg.SIPProvider = "fake"
	c2 := e.open(t)
	w2, err := c2.NewWorker()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(w2.Jobs(), ","); got != "events.consume,events.recover,sip.scheduler,vendor.orders,changelog.partitions,fraud.scan" {
		t.Fatalf("jobs %s", got)
	}
	e.cfg.SIPProvider = ""
	e.cfg.Changelog = config.Changelog{Archive: "local", ArchiveDir: t.TempDir(), MasterKeys: changelogKeys}
	w3, err := e.open(t).NewWorker()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(w3.Jobs(), ","); got != "events.consume,events.recover,vendor.orders,changelog.partitions,changelog.ship,fraud.scan" {
		t.Fatalf("jobs %s", got)
	}
}

// changelogKeys is one 32 byte test master key for the change log archive.
var changelogKeys = "m1:" + base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{3}, 32))

// A change log archive setting that is half there stops the worker at startup instead of quietly not archiving.
func TestChangelogArchiveSettingsAreCheckedAtStartup(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	for _, tc := range []struct {
		cc   config.Changelog
		want string
	}{
		{config.Changelog{Archive: "local", MasterKeys: changelogKeys}, "CHANGELOG_ARCHIVE_DIR"},
		{config.Changelog{Archive: "local", ArchiveDir: "relative/dir", MasterKeys: changelogKeys}, "absolute"},
		{config.Changelog{Archive: "local", ArchiveDir: dir}, "CHANGELOG_MASTER_KEYS"},
		{config.Changelog{Archive: "local", ArchiveDir: dir, MasterKeys: "m1:short"}, "CHANGELOG_MASTER_KEYS"},
		{config.Changelog{Archive: "r2", ArchiveDir: dir, MasterKeys: changelogKeys}, "not supported"},
		{config.Changelog{Archive: "s3", MasterKeys: changelogKeys}, "CHANGELOG_S3_"},
		{config.Changelog{Archive: "s3", S3: config.BackupS3{Region: "ap-south-1", Bucket: "b", AccessKeyID: "id",
			SecretAccessKey: "secret"}}, "CHANGELOG_MASTER_KEYS"},
		{config.Changelog{HotMonths: 2}, "CHANGELOG_HOT_MONTHS"},
	} {
		e.cfg.Changelog = tc.cc
		_, err := e.open(t).NewWorker()
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: %v, want an error naming %s", tc.cc, err, tc.want)
		}
		if err != nil && strings.Contains(err.Error(), "AwMD") {
			t.Errorf("the error shows key material: %v", err)
		}
	}
}

// In production the bucket must be in India.
func TestChangelogBucketMustBeInIndiaInProduction(t *testing.T) {
	e := newEnv(t)
	e.cfg.Env, e.cfg.OTPSender = "production", ""
	e.cfg.Changelog = config.Changelog{Archive: "s3", MasterKeys: changelogKeys, S3: config.BackupS3{Region: "us-east-1",
		Bucket: "b", AccessKeyID: "id", SecretAccessKey: "secret"}}
	if _, err := e.open(t).NewWorker(); err == nil || !strings.Contains(err.Error(), "not in India") {
		t.Fatal(err)
	}
}

// With an archive configured, the running worker ships the change log to it.
func TestWorkerShipsTheChangeLog(t *testing.T) {
	e := newEnv(t)
	dir := t.TempDir()
	e.cfg.Changelog = config.Changelog{Archive: "local", ArchiveDir: dir, MasterKeys: changelogKeys}
	c := e.open(t)
	if _, err := e.db.Admin.Exec(context.Background(), `INSERT INTO tenants (name) VALUES ('Shop A')`); err != nil {
		t.Fatal(err)
	}
	// The job runs at start and then every minute: let every open transaction on the server end first, so the first
	// run can ship the insert.
	waitFor(t, "the transaction horizon to pass the insert", func() bool {
		var past bool
		_ = e.db.Admin.QueryRow(context.Background(), `SELECT pg_snapshot_xmin(pg_current_snapshot()) >
			(SELECT max(txid) FROM changelog.entries)`).Scan(&past)
		return past
	})
	w, err := c.NewWorker()
	if err != nil {
		t.Fatal(err)
	}
	serve(t, c, w)
	// The file is written and read back first; the shipment row comes last, so wait for the row.
	waitFor(t, "a recorded shipment", func() bool {
		var n int
		_ = e.db.Admin.QueryRow(context.Background(), `SELECT count(*) FROM changelog.shipments`).Scan(&n)
		return n > 0
	})
	files, _ := filepath.Glob(filepath.Join(dir, "changelog", "*", "*", "*", "*.jsonl.zst.enc"))
	if len(files) == 0 {
		t.Fatal("a shipment is recorded but no file is in the archive folder")
	}
}

// A panic in a job is logged and the job counts as stopped: /readyz says so and the process keeps running.
func TestJobPanicFlipsReadinessAndDoesNotCrashTheWorker(t *testing.T) {
	e := newEnv(t)
	c := e.open(t)
	w, err := c.NewWorker()
	if err != nil {
		t.Fatal(err)
	}
	w.SIP = &sip.Service{Log: quiet} // no database: its first tick panics
	base, stop := serve(t, c, w)
	waitFor(t, "readyz to report the stopped job", func() bool {
		code, b := get(t, base+"/readyz")
		checks, _ := b["checks"].(map[string]any)
		return code == 503 && checks["jobs"] == "stopped"
	})
	if code, _ := get(t, base+"/healthz"); code != 200 {
		t.Fatalf("healthz %d after the panic", code)
	}
	if err := stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
}

// Serve does not panic when there is no Redis: readiness reports it down.
func TestServeWithoutRedisReportsNotReady(t *testing.T) {
	e := newEnv(t)
	e.cfg.RedisURL = ""
	c := e.openNoFlush(t)
	base, stop := serve(t, c, &wiring.Worker{Consumer: &events.Consumer{DB: c.Pool, Log: quiet}})
	code, b := get(t, base+"/readyz")
	checks, _ := b["checks"].(map[string]any)
	if code != 503 || checks["redis"] != "down" {
		t.Fatalf("readyz %d %v", code, b)
	}
	_ = stop()
}
