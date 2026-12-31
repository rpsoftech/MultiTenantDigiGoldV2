package wiring

import (
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/media"
)

// newMedia builds the service of the shops' uploaded pictures. With MEDIA_STORE empty the service has no store: upload
// is off and says so. A setting that is half there is a startup error, so upload is never silently missing.
func newMedia(cfg config.Config, pool *db.Pool, log *slog.Logger) (*media.Service, error) {
	mc := cfg.Media
	svc := &media.Service{Pool: pool, Log: log}
	switch mc.Store {
	case "":
		log.Info("MEDIA_STORE is not set: pictures cannot be uploaded")
	case "local":
		if mc.Dir == "" || !filepath.IsAbs(mc.Dir) {
			return nil, errors.New("MEDIA_STORE=local needs MEDIA_DIR, an absolute folder path")
		}
		svc.Store = archive.Local{Dir: mc.Dir}
	case "s3":
		o := archive.S3Options(mc.S3)
		if cfg.Env == "production" {
			if err := o.CheckIndia(); err != nil {
				return nil, fmt.Errorf("MEDIA_STORE=s3 in production: %w", err)
			}
		}
		s3, err := archive.NewS3(o)
		if err != nil {
			return nil, fmt.Errorf("MEDIA_STORE=s3 (MEDIA_S3_*): %w", err)
		}
		svc.Store = s3
	default:
		return nil, fmt.Errorf("MEDIA_STORE %q is not supported", mc.Store)
	}
	return svc, nil
}
