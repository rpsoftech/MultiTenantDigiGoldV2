package wiring

import (
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/backup"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
)

// newBackup builds the backup and export service, or returns nil when BACKUP_STORE is empty. A setting that is half
// there is a startup error, never a silent skip: a backup that quietly does not run is the failure this exists to
// prevent. The API uses it to take export requests and serve downloads; the worker also builds the database dump
// and the restore test when BACKUP_DATABASE_URL (and BACKUP_SCRATCH_DATABASE_URL) are set.
func newBackup(cfg config.Config, pool *db.Pool, log *slog.Logger) (*backup.Service, error) {
	bc := cfg.Backup
	var store archive.Store
	switch bc.Store {
	case "":
		log.Info("BACKUP_STORE is not set: no database backups and no tenant exports")
		return nil, nil
	case "local":
		if bc.Dir == "" || !filepath.IsAbs(bc.Dir) {
			return nil, errors.New("BACKUP_STORE=local needs BACKUP_DIR, an absolute folder path")
		}
		store = archive.Local{Dir: bc.Dir}
	case "s3":
		o := archive.S3Options(bc.S3)
		if cfg.Env == "production" {
			if err := o.CheckIndia(); err != nil {
				return nil, fmt.Errorf("BACKUP_STORE=s3 in production: %w", err)
			}
		}
		s3, err := archive.NewS3(o)
		if err != nil {
			return nil, fmt.Errorf("BACKUP_STORE=s3 (BACKUP_S3_*): %w", err)
		}
		store = s3
	default:
		return nil, fmt.Errorf("BACKUP_STORE %q is not supported", bc.Store)
	}
	if bc.MasterKeys == "" {
		return nil, errors.New("BACKUP_STORE needs BACKUP_MASTER_KEYS: backups and exports are always encrypted")
	}
	keys, err := secretbox.ParseKeys(bc.MasterKeys, bc.ActiveKey)
	if err != nil {
		return nil, fmt.Errorf("BACKUP_MASTER_KEYS: %w", err)
	}
	svc := &backup.Service{DB: pool, Store: store, Keys: keys, Log: log, LinkSecret: []byte(bc.LinkSecret)}
	// Only the worker runs the loops that call these.
	svc.AfterBackup = newHeartbeat(cfg.Heartbeat.BackupURL, "backup.run", log)
	svc.AfterExports = newHeartbeat(cfg.Heartbeat.ExportURL, "export.run", log)
	if bc.LinkSecret == "" {
		log.Warn("BACKUP_LINK_SECRET is not set: exports are built but no download link can be issued")
	}
	if bc.DatabaseURL != "" {
		svc.Dumper = backup.PgDump{Bin: bc.PgDump, URL: bc.DatabaseURL}
		if bc.ScratchURL != "" {
			if bc.ScratchURL == bc.DatabaseURL || bc.ScratchURL == cfg.DatabaseURL {
				return nil, errors.New("BACKUP_SCRATCH_DATABASE_URL must not be the live database: the restore test empties it")
			}
			// The test above only catches the same text; PgRestore compares the databases before it empties one.
			svc.Restorer = backup.PgRestore{Bin: bc.PgRestore, ScratchURL: bc.ScratchURL, LiveURL: cfg.DatabaseURL, DumpURL: bc.DatabaseURL}
		} else {
			log.Warn("BACKUP_SCRATCH_DATABASE_URL is not set: backups are taken but the restore test is off")
		}
	} else {
		log.Info("BACKUP_DATABASE_URL is not set: tenant exports run, database backups do not")
	}
	return svc, nil
}
