// Command replay rebuilds a scratch database from the encrypted change log archive. See docs/changelog.md.
//
// It takes the archive settings the worker uses (CHANGELOG_ARCHIVE, CHANGELOG_ARCHIVE_DIR, CHANGELOG_MASTER_KEYS,
// CHANGELOG_ACTIVE_KEY, MIGRATIONS_DIR, DATABASE_URL) and two of its own:
//
//	REPLAY_TARGET_DATABASE_URL  the empty scratch database, required
//	REPLAY_SOURCE_DATABASE_URL  where changelog.shipments is read; DATABASE_URL when not set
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
	if cfg.Changelog.Archive != "local" {
		return replay.Options{}, fmt.Errorf("CHANGELOG_ARCHIVE %q: replay reads the local archive only", cfg.Changelog.Archive)
	}
	if cfg.Changelog.ArchiveDir == "" {
		return replay.Options{}, errors.New("CHANGELOG_ARCHIVE_DIR is required")
	}
	keys, err := secretbox.ParseKeys(cfg.Changelog.MasterKeys, cfg.Changelog.ActiveKey)
	if err != nil {
		return replay.Options{}, fmt.Errorf("CHANGELOG_MASTER_KEYS: %w", err)
	}
	return replay.Options{
		SourceURL: source, TargetURL: target, LiveURL: cfg.DatabaseURL,
		Store:      archive.Local{Dir: cfg.Changelog.ArchiveDir},
		Keys:       keys,
		Migrations: os.DirFS(cfg.MigrationsDir),
	}, nil
}
