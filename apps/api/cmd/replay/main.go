// Command replay rebuilds a scratch database from the encrypted change log archive. See docs/changelog.md.
//
// It takes the archive settings the worker uses (CHANGELOG_ARCHIVE, CHANGELOG_ARCHIVE_DIR, CHANGELOG_MASTER_KEYS,
// CHANGELOG_ACTIVE_KEY, MIGRATIONS_DIR, DATABASE_URL) and its own:
//
//	REPLAY_TARGET_DATABASE_URL  the empty scratch database, required
//	REPLAY_SOURCE_DATABASE_URL  where changelog.shipments is read; DATABASE_URL when not set
//	REPLAY_SKIP_LIVE_CHECK      "true" when the live database is gone: DATABASE_URL is then never dialled
//	REPLAY_S3_BUCKET            read a copy of the archive from this bucket instead of the local folder, with
//	                            REPLAY_S3_ENDPOINT, _REGION, _ACCESS_KEY_ID and _SECRET_ACCESS_KEY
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

// openStore picks where the archive is read from: the bucket of REPLAY_S3_BUCKET, else the worker's local folder.
func openStore(lookup func(string) (string, bool), cfg config.Config) (archive.Store, error) {
	get := func(k string) string { v, _ := lookup(k); return v }
	if bucket := get("REPLAY_S3_BUCKET"); bucket != "" {
		o := archive.S3Options{
			Endpoint: get("REPLAY_S3_ENDPOINT"), Region: get("REPLAY_S3_REGION"), Bucket: bucket,
			AccessKeyID: get("REPLAY_S3_ACCESS_KEY_ID"), SecretAccessKey: get("REPLAY_S3_SECRET_ACCESS_KEY"),
		}
		if cfg.Env == "production" {
			if err := o.CheckIndia(); err != nil {
				return nil, fmt.Errorf("REPLAY_S3_BUCKET in production: %w", err)
			}
		}
		s3, err := archive.NewS3(o)
		if err != nil {
			return nil, fmt.Errorf("REPLAY_S3_*: %w", err)
		}
		return s3, nil
	}
	if cfg.Changelog.Archive != "local" {
		return nil, fmt.Errorf("CHANGELOG_ARCHIVE %q: set it to local, or set REPLAY_S3_BUCKET", cfg.Changelog.Archive)
	}
	if cfg.Changelog.ArchiveDir == "" {
		return nil, errors.New("CHANGELOG_ARCHIVE_DIR is required")
	}
	return archive.Local{Dir: cfg.Changelog.ArchiveDir}, nil
}
