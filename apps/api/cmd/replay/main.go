// Command replay rebuilds a scratch database from the encrypted change log archive. See docs/changelog.md.
//
// It takes the archive settings the worker uses (CHANGELOG_ARCHIVE, CHANGELOG_ARCHIVE_DIR, CHANGELOG_MASTER_KEYS,
// CHANGELOG_ACTIVE_KEY, MIGRATIONS_DIR, DATABASE_URL) and its own:
//
//	REPLAY_TARGET_DATABASE_URL  the empty scratch database, required
//	REPLAY_SOURCE_DATABASE_URL  where changelog.shipments is read; DATABASE_URL when not set
//	REPLAY_SKIP_LIVE_CHECK      "true" when the live database is gone: DATABASE_URL is then never dialled
//	REPLAY_S3_BUCKET            read a copy of the archive from this bucket instead of the worker's archive, with
//	                            REPLAY_S3_ENDPOINT, _REGION, _ACCESS_KEY_ID and _SECRET_ACCESS_KEY
//
// With CHANGELOG_ARCHIVE=s3 the worker's CHANGELOG_S3_* settings are read.
//
// To export one tenant's history instead of rebuilding a database, set REPLAY_EXPORT_TENANT (its uuid) and
// REPLAY_EXPORT_FILE (a new file, written as JSON lines). No target database is needed then.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/replay"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(ctx, os.LookupEnv, log); err != nil {
		log.Error("replay failed", "error", err)
		stop()
		os.Exit(1)
	}
}

func run(ctx context.Context, lookup func(string) (string, bool), log *slog.Logger) error {
	if tenant, _ := lookup("REPLAY_EXPORT_TENANT"); tenant != "" {
		return export(ctx, lookup, tenant, log)
	}
	o, err := options(lookup)
	if err != nil {
		return err
	}
	o.Log = log
	res, err := replay.Run(ctx, o)
	if err != nil {
		return err
	}
	log.Info("replay done", "files", res.Files, "entries", res.Entries, "rows", res.Rows, "not_yet_shipped", res.Unshipped)
	return nil
}

func options(lookup func(string) (string, bool)) (replay.Options, error) {
	cfg, err := config.LoadFrom(lookup)
	if err != nil {
		return replay.Options{}, err
	}
	target, _ := lookup("REPLAY_TARGET_DATABASE_URL")
	if target == "" {
		return replay.Options{}, errors.New("REPLAY_TARGET_DATABASE_URL is required")
	}
	source, _ := lookup("REPLAY_SOURCE_DATABASE_URL")
	if source == "" {
		source = cfg.DatabaseURL
	}
	live := cfg.DatabaseURL
	switch skip, _ := lookup("REPLAY_SKIP_LIVE_CHECK"); skip {
	case "":
	case "true":
		if source == cfg.DatabaseURL {
			return replay.Options{}, errors.New("REPLAY_SKIP_LIVE_CHECK needs REPLAY_SOURCE_DATABASE_URL, a restored copy")
		}
		live = ""
	default:
		return replay.Options{}, errors.New(`REPLAY_SKIP_LIVE_CHECK must be "true" or empty`)
	}
	store, err := openStore(lookup, cfg)
	if err != nil {
		return replay.Options{}, err
	}
	keys, err := secretbox.ParseKeys(cfg.Changelog.MasterKeys, cfg.Changelog.ActiveKey)
	if err != nil {
		return replay.Options{}, fmt.Errorf("CHANGELOG_MASTER_KEYS: %w", err)
	}
	return replay.Options{
		SourceURL: source, TargetURL: target, LiveURL: live,
		Store:      store,
		Keys:       keys,
		Migrations: os.DirFS(cfg.MigrationsDir),
	}, nil
}

// export writes one tenant's history to a new file that only its owner may read. A failed export leaves no file.
func export(ctx context.Context, lookup func(string) (string, bool), tenant string, log *slog.Logger) (err error) {
	cfg, err := config.LoadFrom(lookup)
	if err != nil {
		return err
	}
	path, _ := lookup("REPLAY_EXPORT_FILE")
	if path == "" {
		return errors.New("REPLAY_EXPORT_FILE is required with REPLAY_EXPORT_TENANT")
	}
	source, _ := lookup("REPLAY_SOURCE_DATABASE_URL")
	if source == "" {
		source = cfg.DatabaseURL
	}
	store, err := openStore(lookup, cfg)
	if err != nil {
		return err
	}
	keys, err := secretbox.ParseKeys(cfg.Changelog.MasterKeys, cfg.Changelog.ActiveKey)
	if err != nil {
		return fmt.Errorf("CHANGELOG_MASTER_KEYS: %w", err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("REPLAY_EXPORT_FILE: %w", err)
	}
	defer func() {
		err = errors.Join(err, f.Close())
		if err != nil {
			err = errors.Join(err, os.Remove(path))
		}
	}()
	res, err := replay.Export(ctx, replay.ExportOptions{SourceURL: source, Store: store, Keys: keys, TenantUUID: tenant, Out: f})
	if err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	log.Info("export done", "files", res.Files, "entries", res.Entries, "not_yet_shipped", res.Unshipped)
	return nil
}

// openStore picks where the archive is read from: the bucket of REPLAY_S3_BUCKET, else the worker's archive.
func openStore(lookup func(string) (string, bool), cfg config.Config) (archive.Store, error) {
	get := func(k string) string { v, _ := lookup(k); return v }
	if bucket := get("REPLAY_S3_BUCKET"); bucket != "" {
		return openBucket(cfg, "REPLAY_S3_", archive.S3Options{
			Endpoint: get("REPLAY_S3_ENDPOINT"), Region: get("REPLAY_S3_REGION"), Bucket: bucket,
			AccessKeyID: get("REPLAY_S3_ACCESS_KEY_ID"), SecretAccessKey: get("REPLAY_S3_SECRET_ACCESS_KEY"),
		})
	}
	if cfg.Changelog.Archive == "s3" {
		return openBucket(cfg, "CHANGELOG_S3_", archive.S3Options(cfg.Changelog.S3))
	}
	if cfg.Changelog.Archive != "local" {
		return nil, fmt.Errorf("CHANGELOG_ARCHIVE %q: set it to local or s3, or set REPLAY_S3_BUCKET", cfg.Changelog.Archive)
	}
	if cfg.Changelog.ArchiveDir == "" {
		return nil, errors.New("CHANGELOG_ARCHIVE_DIR is required")
	}
	return archive.Local{Dir: cfg.Changelog.ArchiveDir}, nil
}

// openBucket opens the archive bucket named by the settings that start with prefix.
func openBucket(cfg config.Config, prefix string, o archive.S3Options) (archive.Store, error) {
	if cfg.Env == "production" {
		if err := o.CheckIndia(); err != nil {
			return nil, fmt.Errorf("%sBUCKET in production: %w", prefix, err)
		}
	}
	s3, err := archive.NewS3(o)
	if err != nil {
		return nil, fmt.Errorf("%s*: %w", prefix, err)
	}
	return s3, nil
}
