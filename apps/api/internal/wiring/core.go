// Package wiring builds the dependencies of the two processes, so the API and the worker are made from the same
// parts: one place reads the configuration, opens the database and Redis, and picks providers. Nothing here has
// behaviour of its own.
package wiring

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/redis/go-redis/v9"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/apikeys"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/backup"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/fraud"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pageconfig"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/recon"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sip"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/telemetry"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/vendorbuy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/withdrawal"
)

// Core is what both processes share: configuration, logger, database pool and (optional) Redis.
type Core struct {
	Cfg   config.Config
	Log   *slog.Logger
	Pool  *db.Pool
	Redis *redis.Client // nil when REDIS_URL is empty
	// Telemetry is nil when OTEL_EXPORTER_OTLP_ENDPOINT is empty.
	Telemetry *telemetry.Telemetry
}

// Open connects the database and Redis and, when an endpoint is configured, starts telemetry. service names this
// process in traces and metrics.
func Open(ctx context.Context, cfg config.Config, log *slog.Logger, service ...string) (*Core, error) {
	tel, err := telemetry.Setup(ctx, telemetry.Options{Endpoint: cfg.OTLPEndpoint, Service: strings.Join(service, ""), Version: cfg.Version, Env: cfg.Env}, log)
	if err != nil {
		return nil, err
	}
	log = tel.Logger(log)
	pool, err := db.Connect(ctx, cfg.DatabaseURL, cfg.DatabaseRole, db.WithTracer(tel.DBTracer()))
	if err != nil {
		tel.Shutdown()
		return nil, err
	}
	c := &Core{Cfg: cfg, Log: log, Pool: pool, Telemetry: tel}
	if cfg.RedisURL != "" {
		opts, err := redis.ParseURL(cfg.RedisURL)
		if err != nil {
			c.Close()
			return nil, fmt.Errorf("REDIS_URL: %w", err)
		}
		c.Redis = redis.NewClient(opts)
		if hook := tel.RedisHook(); hook != nil {
			c.Redis.AddHook(hook)
		}
		if err := assertSharedPrefix(ctx, c.Redis, cfg.EventsPrefix); err != nil {
			c.Close()
			return nil, err
		}
	}
	return c, nil
}

// Close releases the connections and sends what telemetry still holds.
func (c *Core) Close() {
	// First: the last metric export still reads the outbox from the database.
	c.Telemetry.Shutdown()
	if c.Redis != nil {
		_ = c.Redis.Close()
	}
	c.Pool.Close()
}

// RedisPinger reports whether Redis answers. Nil when there is no Redis.
func (c *Core) RedisPinger() server.Pinger {
	if c.Redis == nil {
		return nil
	}
	return redisPinger{c.Redis}
}

type redisPinger struct{ c *redis.Client }

func (p redisPinger) Ping(ctx context.Context) error { return p.c.Ping(ctx).Err() }

// APIDeps builds what the HTTP layer needs. The API only saves and publishes events: it never consumes them.
func (c *Core) APIDeps() (server.Deps, error) {
	cfg, log := c.Cfg, c.Log
	deps := server.Deps{Logger: log, DB: c.Pool, Tracer: c.Telemetry.Tracer()}
	resolver := &tenancy.Resolver{Store: tenancy.PGStore{Pool: c.Pool}, TTL: cfg.TenantCacheTTL, Logger: log}
	if c.Redis != nil {
		resolver.Cache = tenancy.RedisCache{Client: c.Redis}
		deps.Redis = redisPinger{c.Redis}
	}
	deps.Resolver = resolver
	// The public read needs no sign in, so it is served whether or not authentication is on.
	// Without a SIP provider no plan can be started (sip_not_available), and the apps are told to hide them.
	deps.PageConfig = &pageconfig.Service{Pool: c.Pool, SIPDisabled: cfg.SIPProvider == ""}
	deps.Pricing = newPricing(c.Pool, c.Redis, cfg.RateMaxAge)
	deps.TLSAskToken = cfg.TLSAskToken
	deps.Domains = tenancy.DomainPolicy{PlatformDomain: cfg.PlatformDomain, Targets: cfg.DomainTargets}
	deps.TrustedProxies = cfg.TrustedProxies

	if cfg.AuthSecret == "" {
		log.Warn("AUTH_SECRET is not set: authentication routes are disabled")
		return deps, nil
	}
	tc, err := newTenantConfig(cfg, c.Pool, log)
	if err != nil {
		return deps, err
	}
	deps.ProviderConfigs = tc
	np, err := newNotifyPartsWith(cfg, log, notifySource(tc))
	if err != nil {
		return deps, err
	}
	// The sender is built by the worker. Building it here only refuses a configuration the worker would refuse.
	if _, err := newOTPSender(cfg, np, log); err != nil {
		return deps, fmt.Errorf("AUTH_SECRET is set but %w", err)
	}
	if c.Redis == nil {
		return deps, errors.New("AUTH_SECRET is set but REDIS_URL is not: one time codes are held in Redis until they are delivered")
	}
	ev := newEventParts(c.Pool, c.Redis, cfg.EventsPrefix, np, log)
	authCfg, err := staffTOTPConfig(cfg, log)
	if err != nil {
		return deps, err
	}
	svc, err := auth.NewService(c.Pool, ev.Dispatcher, authCfg, log)
	if err != nil {
		return deps, err
	}
	deps.Auth = svc
	wirePricingAdmin(&deps, c.Pool)
	deps.APIKeys = &apikeys.Service{Pool: c.Pool, Tenants: tenancy.PGStore{Pool: c.Pool}, Log: log}
	if deps.Webhooks, err = newWebhooks(cfg, c.Pool, c.Redis, log); err != nil {
		return deps, err
	}
	deps.Notifications = ev.Ingestor
	if err := wireLedgerFlows(&deps, cfg, c.Pool, deps.Pricing, ev, log); err != nil {
		return deps, err
	}
	if err := wireKYC(&deps, cfg, c.Pool, ev, log); err != nil {
		return deps, err
	}
	if err := wireSupport(&deps, c.Pool, ev, log); err != nil {
		return deps, err
	}
	deps.Fraud = newFraud(cfg, c.Pool, c.Redis, log)
	if deps.Withdrawal != nil {
		deps.Withdrawal.Risk = deps.Fraud
		deps.Fraud.Requests = deps.Withdrawal // a decision on a held request releases or blocks it
	}
	if err := wirePurchase(&deps, c.Pool, deps.Pricing, tc, ev, log); err != nil {
		return deps, err
	}
	if err := c.wireVault(&deps, ev); err != nil {
		return deps, err
	}
	deps.Recon = newReconReader(c.Pool, log)
	// The API only reads the orders and queues a retry: the worker's job sends them.
	deps.VendorOrders = &vendorbuy.Service{DB: c.Pool, Log: log}
	if deps.Backup, err = newBackup(cfg, c.Pool, log); err != nil {
		return deps, err
	}
	deps.Invoice = newInvoices(cfg, c.Pool, log)
	if deps.Media, err = newMedia(cfg, c.Pool, log); err != nil {
		return deps, err
	}
	WirePlatform(&deps, c.Pool, log)
	return deps, nil
}

// Worker is what the worker process runs.
type Worker struct {
	// Consumer claims events and runs the OTP and notification delivery handlers. Run also starts its recovery job.
	Consumer *events.Consumer
	// Bus is the same consumer and the queue behind the events.EventBus interface.
	Bus events.EventBus
	// SIP is the debit scheduler. Nil when SIP_PROVIDER is empty.
	SIP *sip.Service
	// Partitions keeps the change log's monthly partitions ahead (job changelog.partitions).
	Partitions *changelog.Partitions
	// Shipper copies the change log to its encrypted archive (job changelog.ship). Nil when CHANGELOG_ARCHIVE is empty.
	Shipper *changelog.Shipper
	// VendorBuys buys dynamic price sales from the vendor (job vendor.orders).
	VendorBuys *vendorbuy.Service
	// Fraud runs the periodic fraud scan (job fraud.scan).
	Fraud *fraud.Service
	// Recon is the daily reconciliation job (job recon.daily).
	Recon *recon.Service
	// Backup takes database backups and runs the restore test (job backup.run). Nil unless BACKUP_STORE and
	// BACKUP_DATABASE_URL are set.
	Backup *backup.Service
	// Exports builds the nightly and on demand tenant exports (job export.run). Nil unless BACKUP_STORE is set.
	Exports *backup.Service
	// Heartbeat tells an outside check that the worker is well (job worker.heartbeat). Nil unless
	// HEARTBEAT_WORKER_URL is set.
	Heartbeat func(context.Context)
}

// Jobs names the periodic jobs this worker runs. docs/architecture.md lists the same names.
func (w *Worker) Jobs() []string {
	jobs := []string{"events.consume", "events.recover"}
	if w.SIP != nil {
		jobs = append(jobs, "sip.scheduler")
	}
	if w.VendorBuys != nil {
		jobs = append(jobs, "vendor.orders")
	}
	if w.Partitions != nil {
		jobs = append(jobs, "changelog.partitions")
	}
	if w.Shipper != nil {
		jobs = append(jobs, "changelog.ship")
	}
	if w.Fraud != nil {
		jobs = append(jobs, "fraud.scan")
	}
	if w.Recon != nil {
		jobs = append(jobs, "recon.daily")
	}
	if w.Backup != nil {
		jobs = append(jobs, "backup.run")
	}
	if w.Exports != nil {
		jobs = append(jobs, "export.run")
	}
	if w.Heartbeat != nil {
		jobs = append(jobs, "worker.heartbeat")
	}
	return jobs
}

// NewWorker builds the consumer and the scheduled jobs. It needs Redis, because events travel through it.
func (c *Core) NewWorker() (*Worker, error) {
	cfg, log := c.Cfg, c.Log
	if c.Redis == nil {
		return nil, errors.New("the worker needs REDIS_URL: events travel through Redis")
	}
	tc, err := newTenantConfig(cfg, c.Pool, log)
	if err != nil {
		return nil, err
	}
	np, err := newNotifyPartsWith(cfg, log, notifySource(tc))
	if err != nil {
		return nil, err
	}
	// Without OTP_SENDER authentication is off (the API refuses AUTH_SECRET without it), so no code is ever queued
	// and the code handler is left out. Receipts and other messages are still delivered.
	var sender notify.Sender
	if cfg.OTPSender != "" {
		if sender, err = newOTPSender(cfg, np, log); err != nil {
			return nil, err
		}
	} else {
		log.Info("OTP_SENDER is not set: one time code delivery is off")
	}
	consumer := newConsumer(c.Pool, c.Redis, cfg.EventsPrefix, sender, np, log)
	if err := c.Telemetry.ObserveOutbox(consumer.Backlog); err != nil {
		return nil, err
	}
	staffMail := passwordResetProviders(cfg, np, log)
	auth.PasswordResetMailer{DB: c.Pool, Providers: staffMail, Log: log}.Register(consumer)
	vendorbuy.FailedMailer{DB: c.Pool, Owners: auth.Owners{}, Shops: tenancy.PGStore{Pool: c.Pool}, Providers: staffMail, Log: log}.Register(consumer)
	notifier := newEventParts(c.Pool, c.Redis, cfg.EventsPrefix, np, log).Notifier
	if err := registerPurchaseRefunds(consumer, c.Pool, tc, notifier, log); err != nil {
		return nil, err
	}
	wh, err := newWebhooks(cfg, c.Pool, c.Redis, log)
	if err != nil {
		return nil, err
	}
	wh.Register(consumer)
	w := &Worker{Consumer: consumer, Bus: &events.OutboxBus{
		Bus: &events.Bus{Queue: queueFor(c.Redis, cfg.EventsPrefix), Log: log}, Consumer: consumer}}
	w.Heartbeat = newHeartbeat(cfg.Heartbeat.WorkerURL, "worker", log)
	if w.SIP, err = c.newSIP(np); err != nil {
		return nil, err
	}
	w.VendorBuys = newVendorBuys(cfg, c.Pool, tc, log)
	w.VendorBuys.Owners, w.VendorBuys.Bus = auth.Owners{}, &events.Bus{Queue: queueFor(c.Redis, cfg.EventsPrefix), Log: log}
	w.Partitions = &changelog.Partitions{DB: c.Pool, Log: log, MonthsAhead: changelog.MonthsAhead}
	if w.Shipper, err = newShipper(cfg, c.Pool, log); err != nil {
		return nil, err
	}
	w.Fraud = newFraud(cfg, c.Pool, c.Redis, log)
	// fraud.scan closes held requests nobody decided. That needs the database and a message, not codes.
	w.Fraud.Requests = &withdrawal.Service{DB: c.Pool, Notify: notifier, Log: log}
	if w.Recon, err = newReconJob(c.Pool, tc, log); err != nil {
		return nil, err
	}
	bk, err := newBackup(cfg, c.Pool, log)
	if err != nil {
		return nil, err
	}
	if bk != nil {
		w.Exports = bk
		if bk.Dumper != nil {
			w.Backup = bk
		}
	}
	return w, nil
}

// newShipper builds the change log shipping job, or returns nil when CHANGELOG_ARCHIVE is empty. A setting that is
// half there is a startup error, never a silent skip: an archive that quietly stops is the failure this job exists
// to prevent.
func newShipper(cfg config.Config, pool *db.Pool, log *slog.Logger) (*changelog.Shipper, error) {
	cc := cfg.Changelog
	var store archive.Store
	switch cc.Archive {
	case "":
		if cc.HotMonths > 0 {
			return nil, errors.New("CHANGELOG_HOT_MONTHS needs CHANGELOG_ARCHIVE: nothing is dropped without an archive")
		}
		log.Info("CHANGELOG_ARCHIVE is not set: the change log stays in the database only and is not archived")
		return nil, nil
	case "local":
		if cc.ArchiveDir == "" || !filepath.IsAbs(cc.ArchiveDir) {
			return nil, errors.New("CHANGELOG_ARCHIVE=local needs CHANGELOG_ARCHIVE_DIR, an absolute folder path")
		}
		store = archive.Local{Dir: cc.ArchiveDir}
	case "s3":
		o := archive.S3Options(cc.S3)
		if cfg.Env == "production" {
			if err := o.CheckIndia(); err != nil {
				return nil, fmt.Errorf("CHANGELOG_ARCHIVE=s3 in production: %w", err)
			}
		}
		s3, err := archive.NewS3(o)
		if err != nil {
			return nil, fmt.Errorf("CHANGELOG_ARCHIVE=s3 (CHANGELOG_S3_*): %w", err)
		}
		store = s3
	default:
		return nil, fmt.Errorf("CHANGELOG_ARCHIVE %q is not supported", cc.Archive)
	}
	if cc.MasterKeys == "" {
		return nil, errors.New("CHANGELOG_ARCHIVE needs CHANGELOG_MASTER_KEYS: the archive is always encrypted")
	}
	keys, err := secretbox.ParseKeys(cc.MasterKeys, cc.ActiveKey)
	if err != nil {
		return nil, fmt.Errorf("CHANGELOG_MASTER_KEYS: %w", err)
	}
	return &changelog.Shipper{DB: pool, Store: store, Keys: keys, Log: log, HotMonths: cc.HotMonths}, nil
}

// newSIP builds the SIP scheduler, or returns nil when no payment provider is configured. The only provider today is
// the fake one, refused in production: a real gateway adapter registers here when it exists.
func (c *Core) newSIP(np notifyParts) (*sip.Service, error) {
	cfg := c.Cfg
	switch cfg.SIPProvider {
	case "":
		c.Log.Info("SIP_PROVIDER is not set: the SIP scheduler is off")
		return nil, nil
	case "fake":
		if cfg.Env == "production" {
			return nil, errors.New("SIP_PROVIDER=fake is not allowed when APP_ENV=production")
		}
		c.Log.Warn("SIP_PROVIDER=fake: every SIP debit succeeds, for local and staging use only")
	default:
		return nil, fmt.Errorf("SIP_PROVIDER %q is not supported", cfg.SIPProvider)
	}
	reg := sip.NewRegistry()
	if err := reg.Register(&sip.Fake{}); err != nil {
		return nil, err
	}
	prices := newPricing(c.Pool, c.Redis, cfg.RateMaxAge)
	cal := sip.MarketCalendar{Rates: pricing.RedisSource{Client: c.Redis}}
	ev := newEventParts(c.Pool, c.Redis, cfg.EventsPrefix, np, c.Log)
	return sip.New(c.Pool, prices, reg, cal, ev.Notifier, c.Log)
}

// NewLogger builds the logger both processes use.
func NewLogger(cfg config.Config) *slog.Logger {
	opts := &slog.HandlerOptions{Level: cfg.LogLevel}
	if cfg.LogJSON {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, opts))
}
