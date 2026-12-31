// Package config loads runtime settings from environment variables.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds every runtime setting. Secrets come from the environment only.
type Config struct {
	HTTPAddr        string
	EventsPrefix    string // put before every Redis key of the event queue and the one time code store; the API and the worker must use the same value
	WorkerAddr      string // health endpoints of the worker process
	SIPProvider     string // payment provider the worker's SIP scheduler debits through; "fake" is refused in production, empty turns the scheduler off
	VendorAPIURL    string // base address of the vendor platform the worker buys dynamic price sales from; empty leaves them queued
	DatabaseURL     string
	DatabaseRole    string   // role assumed after connect so row-level security applies
	RedisURL        string   // empty disables the tenant cache
	TLSAskToken     string   // shared secret for /internal/tls/ask; empty disables the endpoint
	PlatformDomain  string   // the platform's own domain; no shop can add it
	DomainTargets   []string // host names and IP addresses a shop's domain must point to; empty means PlatformDomain
	TrustedProxies  []string // proxies whose X-Forwarded-For is believed; empty = loopback and private ranges
	Env             string   // "production" turns on stricter startup checks
	OTPSender       string   // "log" prints codes to the log (never in production), "provider" sends them through the WhatsApp provider
	Notify          Notify
	KYC             KYC
	Secrets         Secrets
	Changelog       Changelog
	Backup          Backup
	Media           Media
	Heartbeat       Heartbeat
	StaffTOTPRoles  string // staff roles that must use an authenticator code, comma separated; "none" turns it off; empty means owner when SECRETS_KEYS is set
	AuthSecret      string // keys the OTP hash; at least 32 characters. Empty disables the auth routes
	MigrationsDir   string
	LogLevel        slog.Level
	LogJSON         bool
	ShutdownTimeout time.Duration
	TenantCacheTTL  time.Duration
	// RateMaxAge is how old the vendor rate may be for a dynamic price while the market is open
	// (RATE_MAX_AGE_SECONDS). The rate service reads the same setting.
	RateMaxAge time.Duration
	Version    string
	// OTLPEndpoint is OTEL_EXPORTER_OTLP_ENDPOINT, the collector for traces and metrics. Empty turns telemetry off.
	// It can carry credentials: never log it.
	OTLPEndpoint string
}

// Notify picks the providers for customer messages and holds their settings. A provider name is a registry key:
// "log" (local and staging only), "whatsapp_cloud", "whatsapp_gateway" or "smtp". Empty means the channel is not used.
// WhatsAppFallbackProvider is tried when the main WhatsApp provider is unavailable (for example a logged out gateway).
type Notify struct {
	WhatsAppProvider         string
	WhatsAppFallbackProvider string
	EmailProvider            string

	WhatsAppCloudPhoneNumberID string
	WhatsAppCloudAccessToken   string
	WhatsAppCloudAppSecret     string
	WhatsAppCloudAPIBase       string // empty means the public Graph API

	WhatsAppGatewayBaseURL string
	WhatsAppGatewayToken   string

	SMTPHost     string
	SMTPPort     string
	SMTPUsername string
	SMTPPassword string
	SMTPFrom     string
}

// Secrets holds the master keys that seal tenant provider credentials at rest. Keys is "id:base64,id2:base64" with
// 32 byte keys; Active names the key that seals new values (it may be left out when there is one key). Empty Keys turns
// per-tenant provider credentials off: providers then use the environment settings only. To rotate, see
// docs/provider-credentials.md.
type Secrets struct {
	Keys   string
	Active string
}

// Changelog turns on shipping the change log to its encrypted archive (worker job changelog.ship). Archive is
// "local" (files under ArchiveDir), "s3" (a bucket, the S3 settings) or empty for off. HotMonths is how many months
// before the current one stay in the database once shipped; 0 keeps everything. MasterKeys seal each tenant's
// archive key, in the same "id:base64,id2:base64" form as SECRETS_KEYS but kept apart from them; ActiveKey names the
// key that seals new tenant keys. See docs/changelog.md.
type Changelog struct {
	Archive    string
	ArchiveDir string
	MasterKeys string
	ActiveKey  string
	HotMonths  int
	S3         BackupS3 // the bucket settings have the same shape and redaction as the backup ones
}

// Backup turns on encrypted database backups and tenant exports. Store is "local" (files under Dir, which may be a
// mount of the separate backup server), "s3" (a bucket, the S3 settings) or empty for off. MasterKeys seal every
// backup and export, in the same "id:base64,id2:base64" form as SECRETS_KEYS but kept apart from them. LinkSecret
// signs export download links (at least 32 characters). DatabaseURL is a role that sees every row, used by the backup
// job's pg_dump; ScratchURL is the empty database the restore test restores into. Without DatabaseURL only the tenant
// exports run. See docs/backups.md.
type Backup struct {
	Store       string
	Dir         string
	MasterKeys  string
	ActiveKey   string
	LinkSecret  string
	DatabaseURL string
	ScratchURL  string
	PgDump      string
	PgRestore   string
	S3          BackupS3
}

// Media turns on the upload of pictures for a shop's pages. Store is "local" (files under Dir), "s3" (a bucket, the S3
// settings) or empty for off. The files are public pictures, so they are not encrypted. See docs/deployment.md.
type Media struct {
	Store string
	Dir   string
	S3    BackupS3 // the bucket settings have the same shape and redaction as the backup ones
}

// BackupS3 names the bucket of BACKUP_STORE=s3 (and of CHANGELOG_ARCHIVE=s3 and MEDIA_STORE=s3). Endpoint is empty for AWS. Never log it: it holds the secret key.
type BackupS3 struct {
	Endpoint        string
	Region          string
	Bucket          string
	AccessKeyID     string
	SecretAccessKey string
}

// String, LogValue and MarshalJSON keep the key out of a log line or a response that is handed this value, alone or
// inside Config.
func (b BackupS3) String() string {
	return fmt.Sprintf("endpoint=%q region=%q bucket=%q keys=[redacted]", b.Endpoint, b.Region, b.Bucket)
}

// GoString implements fmt.GoStringer (the %#v verb).
func (b BackupS3) GoString() string { return b.String() }

// LogValue implements slog.LogValuer.
func (b BackupS3) LogValue() slog.Value { return slog.StringValue(b.String()) }

// MarshalJSON implements json.Marshaler.
func (b BackupS3) MarshalJSON() ([]byte, error) { return json.Marshal(b.String()) }

// Heartbeat holds the addresses the worker's jobs call to show they are alive (docs/monitoring.md). An empty address
// is off. They are secrets: whoever has one can keep a dead job looking alive.
type Heartbeat struct {
	WorkerURL string
	BackupURL string
	ExportURL string
}

// String, LogValue and MarshalJSON keep the addresses out of a log line or a response that is handed this value,
// alone or inside Config.
func (h Heartbeat) String() string {
	return fmt.Sprintf("worker=%t backup=%t export=%t", h.WorkerURL != "", h.BackupURL != "", h.ExportURL != "")
}

// GoString implements fmt.GoStringer (the %#v verb).
func (h Heartbeat) GoString() string { return h.String() }

// LogValue implements slog.LogValuer.
func (h Heartbeat) LogValue() slog.Value { return slog.StringValue(h.String()) }

// MarshalJSON implements json.Marshaler.
func (h Heartbeat) MarshalJSON() ([]byte, error) { return json.Marshal(h.String()) }

// KYC picks the verification provider and holds its settings. Provider is a registry name: "setu", or "fake" (local
// and staging only, it verifies every PAN). Empty disables the KYC routes.
type KYC struct {
	Provider string

	SetuBaseURL           string
	SetuClientID          string
	SetuClientSecret      string
	SetuProductInstanceID string
}

// Load reads configuration from the process environment.
func Load() (Config, error) {
	return LoadFrom(os.LookupEnv)
}

// LoadFrom reads configuration through lookup, which makes it testable.
func LoadFrom(lookup func(string) (string, bool)) (Config, error) {
	get := func(key, def string) string {
		if v, ok := lookup(key); ok && v != "" {
			return v
		}
		return def
	}
	var errs []error

	cfg := Config{
		HTTPAddr:       get("HTTP_ADDR", ":8080"),
		EventsPrefix:   get("EVENTS_REDIS_PREFIX", ""),
		WorkerAddr:     get("WORKER_HTTP_ADDR", ":8083"),
		SIPProvider:    strings.ToLower(get("SIP_PROVIDER", "")),
		VendorAPIURL:   get("VENDOR_API_URL", ""),
		DatabaseURL:    get("DATABASE_URL", ""),
		DatabaseRole:   get("DATABASE_ROLE", "digigold_app"),
		RedisURL:       get("REDIS_URL", ""),
		TLSAskToken:    get("TLS_ASK_TOKEN", ""),
		PlatformDomain: strings.TrimSpace(get("PLATFORM_DOMAIN", "")),
		AuthSecret:     get("AUTH_SECRET", ""),
		StaffTOTPRoles: strings.ToLower(get("STAFF_TOTP_ROLES", "")),
		Env:            strings.ToLower(get("APP_ENV", "")),
		OTPSender:      strings.ToLower(get("OTP_SENDER", "")),
		MigrationsDir:  get("MIGRATIONS_DIR", "db/migrations"),
		Notify: Notify{
			WhatsAppProvider:           strings.ToLower(get("NOTIFY_WHATSAPP_PROVIDER", "")),
			WhatsAppFallbackProvider:   strings.ToLower(get("NOTIFY_WHATSAPP_FALLBACK_PROVIDER", "")),
			EmailProvider:              strings.ToLower(get("NOTIFY_EMAIL_PROVIDER", "")),
			WhatsAppGatewayBaseURL:     get("WHATSAPP_GATEWAY_BASE_URL", ""),
			WhatsAppGatewayToken:       get("WHATSAPP_GATEWAY_TOKEN", ""),
			WhatsAppCloudPhoneNumberID: get("WHATSAPP_CLOUD_PHONE_NUMBER_ID", ""),
			WhatsAppCloudAccessToken:   get("WHATSAPP_CLOUD_ACCESS_TOKEN", ""),
			WhatsAppCloudAppSecret:     get("WHATSAPP_CLOUD_APP_SECRET", ""),
			WhatsAppCloudAPIBase:       get("WHATSAPP_CLOUD_API_BASE", ""),
			SMTPHost:                   get("SMTP_HOST", ""),
			SMTPPort:                   get("SMTP_PORT", ""),
			SMTPUsername:               get("SMTP_USERNAME", ""),
			SMTPPassword:               get("SMTP_PASSWORD", ""),
			SMTPFrom:                   get("SMTP_FROM", ""),
		},
		Secrets: Secrets{Keys: get("SECRETS_KEYS", ""), Active: get("SECRETS_ACTIVE_KEY", "")},
		Changelog: Changelog{
			Archive:    strings.ToLower(get("CHANGELOG_ARCHIVE", "")),
			ArchiveDir: get("CHANGELOG_ARCHIVE_DIR", ""),
			MasterKeys: get("CHANGELOG_MASTER_KEYS", ""),
			ActiveKey:  get("CHANGELOG_ACTIVE_KEY", ""),
			S3: BackupS3{
				Endpoint:        get("CHANGELOG_S3_ENDPOINT", ""),
				Region:          get("CHANGELOG_S3_REGION", ""),
				Bucket:          get("CHANGELOG_S3_BUCKET", ""),
				AccessKeyID:     get("CHANGELOG_S3_ACCESS_KEY_ID", ""),
				SecretAccessKey: get("CHANGELOG_S3_SECRET_ACCESS_KEY", ""),
			},
		},
		Backup: Backup{
			Store:       strings.ToLower(get("BACKUP_STORE", "")),
			Dir:         get("BACKUP_DIR", ""),
			MasterKeys:  get("BACKUP_MASTER_KEYS", ""),
			ActiveKey:   get("BACKUP_ACTIVE_KEY", ""),
			LinkSecret:  get("BACKUP_LINK_SECRET", ""),
			DatabaseURL: get("BACKUP_DATABASE_URL", ""),
			ScratchURL:  get("BACKUP_SCRATCH_DATABASE_URL", ""),
			PgDump:      get("BACKUP_PG_DUMP", ""),
			PgRestore:   get("BACKUP_PG_RESTORE", ""),
			S3: BackupS3{
				Endpoint:        get("BACKUP_S3_ENDPOINT", ""),
				Region:          get("BACKUP_S3_REGION", ""),
				Bucket:          get("BACKUP_S3_BUCKET", ""),
				AccessKeyID:     get("BACKUP_S3_ACCESS_KEY_ID", ""),
				SecretAccessKey: get("BACKUP_S3_SECRET_ACCESS_KEY", ""),
			},
		},
		Media: Media{
			Store: strings.ToLower(get("MEDIA_STORE", "")),
			Dir:   get("MEDIA_DIR", ""),
			S3: BackupS3{
				Endpoint:        get("MEDIA_S3_ENDPOINT", ""),
				Region:          get("MEDIA_S3_REGION", ""),
				Bucket:          get("MEDIA_S3_BUCKET", ""),
				AccessKeyID:     get("MEDIA_S3_ACCESS_KEY_ID", ""),
				SecretAccessKey: get("MEDIA_S3_SECRET_ACCESS_KEY", ""),
			},
		},
		Heartbeat: Heartbeat{
			WorkerURL: get("HEARTBEAT_WORKER_URL", ""),
			BackupURL: get("HEARTBEAT_BACKUP_URL", ""),
			ExportURL: get("HEARTBEAT_EXPORT_URL", ""),
		},
		KYC: KYC{
			Provider:              strings.ToLower(get("KYC_PROVIDER", "")),
			SetuBaseURL:           get("SETU_BASE_URL", ""),
			SetuClientID:          get("SETU_CLIENT_ID", ""),
			SetuClientSecret:      get("SETU_CLIENT_SECRET", ""),
			SetuProductInstanceID: get("SETU_PRODUCT_INSTANCE_ID", ""),
		},
		LogJSON: get("LOG_FORMAT", "json") != "text",

		OTLPEndpoint: get("OTEL_EXPORTER_OTLP_ENDPOINT", ""),
		Version:      get("APP_VERSION", ""),
	}
	if cfg.DatabaseURL == "" {
		errs = append(errs, errors.New("DATABASE_URL is required"))
	}

	if cfg.AuthSecret != "" && len(cfg.AuthSecret) < 32 {
		errs = append(errs, errors.New("AUTH_SECRET must be at least 32 characters"))
	}

	if cfg.Backup.LinkSecret != "" && len(cfg.Backup.LinkSecret) < 32 {
		errs = append(errs, errors.New("BACKUP_LINK_SECRET must be at least 32 characters"))
	}

	for _, h := range []struct{ key, value string }{
		{"HEARTBEAT_WORKER_URL", cfg.Heartbeat.WorkerURL},
		{"HEARTBEAT_BACKUP_URL", cfg.Heartbeat.BackupURL},
		{"HEARTBEAT_EXPORT_URL", cfg.Heartbeat.ExportURL},
	} {
		if h.value == "" {
			continue
		}
		// The value is a secret, so the error names the setting only.
		if u, err := url.Parse(h.value); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf("%s must be an http or https URL", h.key))
		}
	}

	if cfg.OTLPEndpoint != "" {
		// The exporter would silently fall back to localhost on a bad address. The value is not echoed.
		u, err := url.Parse(cfg.OTLPEndpoint)
		switch {
		case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
			errs = append(errs, errors.New("OTEL_EXPORTER_OTLP_ENDPOINT must be an http or https URL"))
		case u.User != nil:
			// The exporter drops them, so they would never reach the collector.
			errs = append(errs, errors.New("OTEL_EXPORTER_OTLP_ENDPOINT must not hold a user or password: use OTEL_EXPORTER_OTLP_HEADERS"))
		}
	}

	for _, p := range strings.Split(get("TRUSTED_PROXIES", ""), ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if _, _, err := net.ParseCIDR(p); err != nil && net.ParseIP(p) == nil {
			errs = append(errs, fmt.Errorf("TRUSTED_PROXIES: %q is not an IP or CIDR", p))
			continue
		}
		cfg.TrustedProxies = append(cfg.TrustedProxies, p)
	}

	for _, t := range strings.Split(get("DOMAIN_TARGETS", ""), ",") {
		t = strings.TrimSpace(t)
		if t == "" {
			continue
		}
		if net.ParseIP(t) == nil && strings.ContainsAny(t, ":/ ") {
			errs = append(errs, fmt.Errorf("DOMAIN_TARGETS: %q is not a host name or an IP address", t))
			continue
		}
		cfg.DomainTargets = append(cfg.DomainTargets, t)
	}

	var lvl slog.Level
	if err := lvl.UnmarshalText([]byte(get("LOG_LEVEL", "info"))); err != nil {
		errs = append(errs, fmt.Errorf("LOG_LEVEL: %w", err))
	}
	cfg.LogLevel = lvl

	var err error
	if cfg.ShutdownTimeout, err = duration(get("SHUTDOWN_TIMEOUT", "15s")); err != nil {
		errs = append(errs, fmt.Errorf("SHUTDOWN_TIMEOUT: %w", err))
	}
	if cfg.TenantCacheTTL, err = duration(get("TENANT_CACHE_TTL", "60s")); err != nil {
		errs = append(errs, fmt.Errorf("TENANT_CACHE_TTL: %w", err))
	}
	// The same rule as the rate service: a silent default would hide a typo in a setting that guards money.
	rateAge := get("RATE_MAX_AGE_SECONDS", "30")
	if n, err := strconv.Atoi(strings.TrimSpace(rateAge)); err != nil || n <= 0 {
		errs = append(errs, fmt.Errorf("RATE_MAX_AGE_SECONDS: want a positive whole number of seconds, got %q", rateAge))
	} else {
		cfg.RateMaxAge = time.Duration(n) * time.Second
	}
	if v := get("CHANGELOG_HOT_MONTHS", ""); v != "" {
		if cfg.Changelog.HotMonths, err = strconv.Atoi(v); err != nil || cfg.Changelog.HotMonths < 0 || cfg.Changelog.HotMonths > 120 {
			errs = append(errs, errors.New("CHANGELOG_HOT_MONTHS must be a whole number from 0 to 120"))
		}
	}
	return cfg, errors.Join(errs...)
}

func duration(s string) (time.Duration, error) {
	d, err := time.ParseDuration(strings.TrimSpace(s))
	if err != nil {
		return 0, err
	}
	if d <= 0 {
		return 0, errors.New("must be positive")
	}
	return d, nil
}
