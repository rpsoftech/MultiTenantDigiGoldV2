// Package replay rebuilds a scratch database from the encrypted change log archive (issue #58). It goes by
// changelog.shipments of a source database, applies each row's entries in version order and stops when a file or a
// version is missing. See docs/changelog.md for what a replay can and cannot restore.
package replay

import (
	"context"
	"crypto/rand"
	"embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sqlq"
)

//go:embed queries/*.sql
var queryFiles embed.FS

var queries = sqlq.Load(queryFiles, "queries")

var (
	// ErrLiveTarget means the target is the source or the live database.
	ErrLiveTarget = errors.New("replay: the target is the source or the live database")
	// ErrTargetNotEmpty means the target already holds tables, functions, types or schemas.
	ErrTargetNotEmpty = errors.New("replay: the target database is not empty")
	// ErrMissingFile means a file listed in changelog.shipments is not in the archive.
	ErrMissingFile = errors.New("replay: archive file is missing")
	// ErrBadFile means an archive file does not match its record in changelog.shipments or does not open.
	ErrBadFile = errors.New("replay: archive file does not match")
	// ErrGap means a version of a row is in neither the archive nor the entries still waiting to be shipped.
	ErrGap = errors.New("replay: gap in the change log")
	// ErrNotShipped means the archive holds a later version of a row than one still waiting to be shipped.
	ErrNotShipped = errors.New("replay: shipping has not caught up, run again later")
)

// Options say what to replay and where to.
type Options struct {
	// SourceURL is the database whose changelog.shipments, tenant keys and row versions describe the archive: the
	// live database or a restored copy of it. It is only read. The role must own the change log.
	SourceURL string
	// TargetURL is the scratch database. It must be empty, and its role a superuser.
	TargetURL string
	// LiveURL is the live database when the source is a copy of it. The target is refused when it is this one. Empty
	// skips that check, for when the live database is gone.
	LiveURL string
	// Store holds the archive files.
	Store archive.Store
	// Keys are the master keys (CHANGELOG_MASTER_KEYS).
	Keys *secretbox.Keyring
	// Migrations build the target's schema.
	Migrations fs.FS
	Log        *slog.Logger
}

// Result says what a replay did.
type Result struct {
	Files   int
	Entries int // entries applied, without the repeats
	Rows    int // rows present in the target afterwards
	// Unshipped is how many entries of the source were not yet in the archive. The target does not have them.
	Unshipped int
}

// Run reads and checks the whole archive first and only then writes to the target, so a missing file or a gap leaves
// the target empty.
func Run(ctx context.Context, o Options) (Result, error) {
	var res Result
	if o.SourceURL == "" || o.TargetURL == "" || o.Store == nil || o.Keys == nil || o.Migrations == nil {
		return res, errors.New("replay: needs a source, a target, an archive store, master keys and migrations")
	}
	if o.Log == nil {
		o.Log = slog.Default()
	}
	if err := checkTarget(ctx, o); err != nil {
		return res, err
	}
	rows, err := readArchive(ctx, o, &res)
	if err != nil {
		return res, err
	}
	if err := load(ctx, o, rows, &res); err != nil {
		return res, err
	}
	return res, nil
}

// checkTarget refuses a target that is the source or the live database, is not empty or cannot be loaded.
func checkTarget(ctx context.Context, o Options) error {
	target, err := pgx.Connect(ctx, o.TargetURL)
	if err != nil {
		return fmt.Errorf("replay: connect target: %w", err)
	}
	defer target.Close(context.WithoutCancel(ctx))

	for _, other := range []struct{ role, url string }{{"source", o.SourceURL}, {"live database", o.LiveURL}} {
		if other.url == "" {
			continue
		}
		same, err := sameDatabase(ctx, target, other.role, other.url)
		if err != nil {
			return err
		}
		if same {
			return ErrLiveTarget
		}
	}

	var notEmpty, privileged bool
	if err := target.QueryRow(ctx, queries.Q("TargetNotEmpty")).Scan(&notEmpty); err != nil {
		return fmt.Errorf("replay: inspect target: %w", err)
	}
	if notEmpty {
		return ErrTargetNotEmpty
	}
	if err := target.QueryRow(ctx, queries.Q("TargetRolePrivileged")).Scan(&privileged); err != nil {
		return fmt.Errorf("replay: inspect target role: %w", err)
	}
	// Loading switches off triggers and foreign keys and writes under forced row-level security.
	if !privileged {
		return errors.New("replay: the target role must be a superuser")
	}
	if _, err := target.Exec(ctx, "SET session_replication_role = replica"); err != nil {
		return fmt.Errorf("replay: the target role must be a superuser: %w", err)
	}
	return nil
}

// sameDatabase takes an advisory lock through otherURL and tries it on target. Advisory locks belong to one database,
// so this holds whatever host name, address or login the two connection strings use.
func sameDatabase(ctx context.Context, target *pgx.Conn, role, otherURL string) (bool, error) {
	other, err := pgx.Connect(ctx, otherURL)
	if err != nil {
		return false, fmt.Errorf("replay: connect %s: %w", role, err)
	}
	defer other.Close(context.WithoutCancel(ctx))

	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return false, err
	}
	key := int64(binary.BigEndian.Uint64(b[:]))
	if _, err := other.Exec(ctx, "SELECT pg_advisory_lock($1)", key); err != nil {
		return false, fmt.Errorf("replay: lock %s: %w", role, err)
	}
	var free bool
	if err := target.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", key).Scan(&free); err != nil {
		return false, fmt.Errorf("replay: lock target: %w", err)
	}
	if free {
		if _, err := target.Exec(ctx, "SELECT pg_advisory_unlock($1)", key); err != nil {
			return false, fmt.Errorf("replay: unlock target: %w", err)
		}
	}
	return !free, nil
}

// connectSource opens the source as the owner of the change log.
func connectSource(ctx context.Context, url string) (*db.Pool, error) {
	p, err := db.Connect(ctx, url, "")
	if err != nil {
		return nil, fmt.Errorf("replay: connect source: %w", err)
	}
	return p, nil
}
