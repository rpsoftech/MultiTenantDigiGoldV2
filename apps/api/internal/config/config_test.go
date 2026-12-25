package config

import (
	"bytes"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func lookup(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := LoadFrom(lookup(map[string]string{"DATABASE_URL": "postgres://x"}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPAddr != ":8080" || cfg.DatabaseRole != "digigold_app" || cfg.LogLevel != slog.LevelInfo {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
	if cfg.ShutdownTimeout != 15*time.Second || cfg.TenantCacheTTL != time.Minute || !cfg.LogJSON {
		t.Fatalf("unexpected defaults: %+v", cfg)
	}
}

func TestLoadOverrides(t *testing.T) {
	cfg, err := LoadFrom(lookup(map[string]string{
		"DATABASE_URL": "postgres://x", "HTTP_ADDR": ":9000", "LOG_LEVEL": "debug", "LOG_FORMAT": "text",
		"SHUTDOWN_TIMEOUT": "2s", "TENANT_CACHE_TTL": "5m", "REDIS_URL": "redis://r", "APP_VERSION": "1.2.3", "TLS_ASK_TOKEN": "s3cret",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPAddr != ":9000" || cfg.LogLevel != slog.LevelDebug || cfg.LogJSON ||
		cfg.ShutdownTimeout != 2*time.Second || cfg.TenantCacheTTL != 5*time.Minute ||
		cfg.RedisURL != "redis://r" || cfg.Version != "1.2.3" || cfg.TLSAskToken != "s3cret" {
		t.Fatalf("unexpected config: %+v", cfg)
	}
}

func TestLoadErrors(t *testing.T) {
	cases := map[string]map[string]string{
		"missing database": {},
		"bad log level":    {"DATABASE_URL": "x", "LOG_LEVEL": "loud"},
		"bad duration":     {"DATABASE_URL": "x", "SHUTDOWN_TIMEOUT": "soon"},
		"non positive ttl": {"DATABASE_URL": "x", "TENANT_CACHE_TTL": "0s"},
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadFrom(lookup(env)); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestLoadChangelogSettings(t *testing.T) {
	cfg, err := LoadFrom(lookup(map[string]string{"DATABASE_URL": "postgres://x"}))
	if err != nil || cfg.Changelog != (Changelog{}) {
		t.Fatalf("shipping must be off by default: %v %+v", err, cfg.Changelog)
	}
	cfg, err = LoadFrom(lookup(map[string]string{"DATABASE_URL": "postgres://x", "CHANGELOG_ARCHIVE": "LOCAL",
		"CHANGELOG_ARCHIVE_DIR": "/srv/archive", "CHANGELOG_MASTER_KEYS": "k1:abc", "CHANGELOG_ACTIVE_KEY": "k1"}))
	want := Changelog{Archive: "local", ArchiveDir: "/srv/archive", MasterKeys: "k1:abc", ActiveKey: "k1"}
	if err != nil || cfg.Changelog != want {
		t.Fatalf("overrides: %v %+v", err, cfg.Changelog)
	}
}

func TestLoadWorkerSettings(t *testing.T) {
	cfg, err := LoadFrom(lookup(map[string]string{"DATABASE_URL": "postgres://x"}))
	if err != nil || cfg.WorkerAddr != ":8083" || cfg.SIPProvider != "" {
		t.Fatalf("defaults: %v %+v", err, cfg)
	}
	cfg, err = LoadFrom(lookup(map[string]string{"DATABASE_URL": "postgres://x", "WORKER_HTTP_ADDR": ":9100", "SIP_PROVIDER": "FAKE", "EVENTS_REDIS_PREFIX": "stg:"}))
	if err != nil || cfg.WorkerAddr != ":9100" || cfg.SIPProvider != "fake" || cfg.EventsPrefix != "stg:" {
		t.Fatalf("overrides: %v %+v", err, cfg)
	}
}

func TestBackupKeysNeverPrint(t *testing.T) {
	const id, secret = "AKIDVERYSECRETID", "very-secret-access-key-value"
	cfg, err := LoadFrom(lookup(map[string]string{
		"DATABASE_URL": "postgres://x", "BACKUP_S3_BUCKET": "the-bucket",
		"BACKUP_S3_ACCESS_KEY_ID": id, "BACKUP_S3_SECRET_ACCESS_KEY": secret,
	}))
	if err != nil || cfg.Backup.S3.SecretAccessKey != secret || cfg.Backup.S3.AccessKeyID != id {
		t.Fatalf("keys not loaded: %v", err)
	}
	var out bytes.Buffer
	for _, h := range []slog.Handler{slog.NewJSONHandler(&out, nil), slog.NewTextHandler(&out, nil)} {
		slog.New(h).Info("x", "s3", cfg.Backup.S3, "backup", cfg.Backup, "cfg", cfg)
	}
	fmt.Fprintf(&out, "%v %+v %#v %s", cfg.Backup.S3, cfg, cfg.Backup, cfg.Backup.S3)
	if s := out.String(); strings.Contains(s, id) || strings.Contains(s, secret) || !strings.Contains(s, "the-bucket") {
		t.Fatalf("keys printed or bucket lost: %s", s)
	}
}

func TestChangelogArchiveSettings(t *testing.T) {
	const id, secret = "AKIDCHANGELOGID", "changelog-secret-access-key"
	env := map[string]string{"DATABASE_URL": "postgres://x", "CHANGELOG_ARCHIVE": "S3", "CHANGELOG_S3_BUCKET": "the-log",
		"CHANGELOG_S3_REGION": "ap-south-1", "CHANGELOG_S3_ENDPOINT": "https://s3.example.test",
		"CHANGELOG_S3_ACCESS_KEY_ID": id, "CHANGELOG_S3_SECRET_ACCESS_KEY": secret}
	cfg, err := LoadFrom(lookup(env))
	want := BackupS3{Endpoint: "https://s3.example.test", Region: "ap-south-1", Bucket: "the-log", AccessKeyID: id, SecretAccessKey: secret}
	if err != nil || cfg.Changelog.Archive != "s3" || cfg.Changelog.S3 != want || cfg.Changelog.HotMonths != 0 {
		t.Fatalf("not loaded: %v", err)
	}
	var out bytes.Buffer
	slog.New(slog.NewJSONHandler(&out, nil)).Info("x", "changelog", cfg.Changelog, "cfg", cfg)
	fmt.Fprintf(&out, "%+v %#v", cfg.Changelog, cfg.Changelog)
	if s := out.String(); strings.Contains(s, id) || strings.Contains(s, secret) {
		t.Fatalf("keys printed: %s", s)
	}
	env["CHANGELOG_HOT_MONTHS"] = "3"
	if cfg, err = LoadFrom(lookup(env)); err != nil || cfg.Changelog.HotMonths != 3 {
		t.Fatal(cfg.Changelog.HotMonths, err)
	}
	for _, bad := range []string{"-1", "121", "two", "1.5"} {
		env["CHANGELOG_HOT_MONTHS"] = bad
		if _, err := LoadFrom(lookup(env)); err == nil || !strings.Contains(err.Error(), "CHANGELOG_HOT_MONTHS") {
			t.Errorf("%q: %v", bad, err)
		}
	}
}

func TestOTLPEndpoint(t *testing.T) {
	load := func(v string) (Config, error) {
		return LoadFrom(func(k string) (string, bool) {
			switch k {
			case "DATABASE_URL":
				return "postgres://x", true
			case "OTEL_EXPORTER_OTLP_ENDPOINT":
				return v, v != ""
			}
			return "", false
		})
	}
	if c, err := load(""); err != nil || c.OTLPEndpoint != "" {
		t.Fatalf("unset: %q %v", c.OTLPEndpoint, err)
	}
	if c, err := load("http://collector:4318"); err != nil || c.OTLPEndpoint != "http://collector:4318" {
		t.Fatalf("set: %q %v", c.OTLPEndpoint, err)
	}
	for _, bad := range []string{"collector:4318", "ftp://user:s3cret@collector", "https://", "https://user:s3cret@collector:4318"} {
		_, err := load(bad)
		if err == nil || !strings.Contains(err.Error(), "OTEL_EXPORTER_OTLP_ENDPOINT") || strings.Contains(err.Error(), "s3cret") {
			t.Errorf("%q: want an error that names the setting only, got %v", bad, err)
		}
	}
}
