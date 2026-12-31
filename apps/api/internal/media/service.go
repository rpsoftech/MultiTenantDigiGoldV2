// Package media keeps the pictures a shop uploads for its pages. The bytes go to a store (a folder or an S3
// compatible bucket), one row per picture describes them, and anyone may read a picture on the shop's own domain.
package media

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/media/mediadb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
)

// What one shop may keep and send, unless the Service says otherwise. Nothing is removed yet, so the limits are for
// the life of the shop.
const (
	DefaultMaxFiles      = 500
	DefaultMaxTotalBytes = 200 << 20
	// DefaultUploads is how many uploads a shop may try in UploadWindow.
	DefaultUploads = 30
	UploadWindow   = 10 * time.Minute

	// decoders is how many pictures are decoded at once. A picture of MaxSide by MaxSide takes up to 130 MB while
	// it is worked on.
	decoders = 2
)

var (
	// ErrOff means no store is set, so there is no upload.
	ErrOff = errors.New("media: upload is off")
	// ErrNotFound means the shop has no such picture.
	ErrNotFound = errors.New("media: not found")
	// ErrFull means the shop is at its limit of files or of bytes.
	ErrFull = errors.New("media: the shop's limit is reached")
	// ErrStorage means the store did not take the file. No row was written.
	ErrStorage = errors.New("media: the store failed")
)

var decoding = make(chan struct{}, decoders)

// File is one stored picture.
type File struct {
	UUID        string
	ContentType string
	Size        int64
	Width       int
	Height      int
	CreatedAt   time.Time
}

// Actor is who uploads.
type Actor struct {
	StaffID int64
	IP      string
}

// Service stores and serves the pictures of the tenant in the context.
type Service struct {
	Pool *db.Pool
	// Store holds the bytes. Nil means upload is off.
	Store archive.Store
	Log   *slog.Logger
	Now   func() time.Time // nil means time.Now
	// Zero means the default.
	MaxFiles      int
	MaxTotalBytes int64
	Uploads       int
}

// Enabled reports whether there is a store.
func (s *Service) Enabled() bool { return s.Store != nil }

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) tx(ctx context.Context, fn func(ctx context.Context, q *mediadb.Queries, tx pgx.Tx, tenantID int64) error) error {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	return s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return fn(ctx, mediadb.New(tx), tx, tenantID)
	})
}

// Upload checks the picture, writes it new and keeps it. The same picture again returns the stored one, with created
// false.
//
// The order matters: the file goes to the store first, outside any transaction, and the row is added after it. A
// failure in between leaves a file nothing points at, and never a row without a file.
func (s *Service) Upload(ctx context.Context, a Actor, src []byte) (f File, created bool, err error) {
	if !s.Enabled() {
		return File{}, false, ErrOff
	}
	shop, ok := tenancy.FromContext(ctx)
	if !ok {
		return File{}, false, db.ErrNoTenant
	}
	select {
	case decoding <- struct{}{}:
	case <-ctx.Done():
		return File{}, false, ctx.Err()
	}
	pic, err := func() (picture, error) {
		defer func() { <-decoding }()
		return rewrite(src)
	}()
	if err != nil {
		return File{}, false, err
	}
	sum := sha256.Sum256(pic.body)
	hash := hex.EncodeToString(sum[:])
	key := shop.UUID + "/media/" + hash + "." + pic.ext

	var have bool
	err = s.tx(ctx, func(ctx context.Context, q *mediadb.Queries, _ pgx.Tx, tenantID int64) error {
		row, err := q.GetByHash(ctx, mediadb.GetByHashParams{TenantID: tenantID, Sha256: hash})
		if errors.Is(err, pgx.ErrNoRows) {
			// Refused before the file is written, so a full shop leaves nothing behind.
			return s.room(ctx, q, tenantID, len(pic.body))
		}
		if err != nil {
			return fmt.Errorf("media: by hash: %w", err)
		}
		have, f = true, fileOf(mediadb.ListRow(row))
		return nil
	})
	if err != nil {
		return File{}, false, err
	}
	if have {
		// A file that was lost, for example by restoring the database without the files, is written again.
		ok, err := s.Store.Exists(ctx, key)
		if err != nil {
			return File{}, false, fmt.Errorf("%w: %w", ErrStorage, err)
		}
		if ok {
			return f, false, nil
		}
	}
	if err := s.Store.Put(ctx, key, pic.body); err != nil {
		return File{}, false, fmt.Errorf("%w: %w", ErrStorage, err)
	}

	err = s.tx(ctx, func(ctx context.Context, q *mediadb.Queries, tx pgx.Tx, tenantID int64) error {
		if err := q.LockUploads(ctx, tenantID); err != nil {
			return fmt.Errorf("media: lock: %w", err)
		}
		row, err := q.GetByHash(ctx, mediadb.GetByHashParams{TenantID: tenantID, Sha256: hash})
		if err == nil {
			f = fileOf(mediadb.ListRow(row))
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("media: by hash: %w", err)
		}
		if err := s.room(ctx, q, tenantID, len(pic.body)); err != nil {
			return err
		}
		ins, err := q.Insert(ctx, mediadb.InsertParams{TenantID: tenantID, ContentType: pic.contentType,
			SizeBytes: int64(len(pic.body)), Width: int32(pic.width), Height: int32(pic.height), Sha256: hash,
			StorageKey: key, UploadedBy: a.StaffID})
		if err != nil {
			return fmt.Errorf("media: insert: %w", err)
		}
		f, created = File{UUID: ins.Uuid, ContentType: pic.contentType, Size: int64(len(pic.body)), Width: pic.width,
			Height: pic.height, CreatedAt: ins.CreatedAt}, true
		return audit.Append(ctx, tx, tenantID, s.now(), audit.Entry{ActorType: "staff", ActorID: a.StaffID,
			Action: "media.upload", Entity: "media_file", EntityID: ins.ID, IP: a.IP,
			Detail: map[string]any{"content_type": pic.contentType, "size_bytes": len(pic.body)}})
	})
	if err != nil {
		return File{}, false, err
	}
	return f, created, nil
}

// room refuses one more file of size bytes when the shop is at a limit.
func (s *Service) room(ctx context.Context, q *mediadb.Queries, tenantID int64, size int) error {
	used, err := q.Usage(ctx, tenantID)
	if err != nil {
		return fmt.Errorf("media: usage: %w", err)
	}
	maxFiles, maxBytes := s.MaxFiles, s.MaxTotalBytes
	if maxFiles == 0 {
		maxFiles = DefaultMaxFiles
	}
	if maxBytes == 0 {
		maxBytes = DefaultMaxTotalBytes
	}
	if used.Files >= int64(maxFiles) || used.Bytes+int64(size) > maxBytes {
		return ErrFull
	}
	return nil
}

func fileOf(r mediadb.ListRow) File {
	return File{UUID: r.Uuid, ContentType: r.ContentType, Size: r.SizeBytes, Width: int(r.Width), Height: int(r.Height),
		CreatedAt: r.CreatedAt}
}

// List returns the shop's pictures, newest first.
func (s *Service) List(ctx context.Context) ([]File, error) {
	out := []File{}
	err := s.tx(ctx, func(ctx context.Context, q *mediadb.Queries, _ pgx.Tx, tenantID int64) error {
		rows, err := q.List(ctx, tenantID)
		if err != nil {
			return fmt.Errorf("media: list: %w", err)
		}
		for _, r := range rows {
			out = append(out, fileOf(r))
		}
		return nil
	})
	return out, err
}

// Open returns a picture of the shop in the context with its bytes. Another shop's uuid is ErrNotFound.
func (s *Service) Open(ctx context.Context, uuid string) (contentType string, body []byte, err error) {
	if !s.Enabled() {
		return "", nil, ErrNotFound
	}
	var key string
	err = s.tx(ctx, func(ctx context.Context, q *mediadb.Queries, _ pgx.Tx, tenantID int64) error {
		row, err := q.GetByUUID(ctx, mediadb.GetByUUIDParams{TenantID: tenantID, Uuid: uuid})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("media: by uuid: %w", err)
		}
		contentType, key = row.ContentType, row.StorageKey
		return nil
	})
	if err != nil {
		return "", nil, err
	}
	body, err = s.Store.Get(ctx, key)
	if errors.Is(err, archive.ErrNotFound) {
		s.Log.ErrorContext(ctx, "media: a row has no file in the store", "key", key)
		return "", nil, ErrNotFound
	}
	if err != nil {
		return "", nil, fmt.Errorf("%w: %w", ErrStorage, err)
	}
	return contentType, body, nil
}
