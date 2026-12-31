package testutil

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

// Arbitrary constant: serialises the test processes that build the template. Not the migration lock.
const templateLockID int64 = 727_000_002

const renameAttempts = 4

var templates struct {
	mu    sync.Mutex
	names map[string]string // server URL to template database name
}

// templateDB returns the name of a migrated database on the server that test databases are copied from. Applying
// every migration for every test made the largest packages run past the go test time limit, so it is done once per
// server and set of migrations, and shared by all test packages.
func templateDB(ctx context.Context, admin *pgxpool.Pool, base string) (string, error) {
	templates.mu.Lock()
	defer templates.mu.Unlock()
	if name, ok := templates.names[base]; ok {
		return name, nil
	}
	files := os.DirFS(MigrationsDir())
	name, err := templateName(files, time.Now())
	if err != nil {
		return "", err
	}
	if err := buildTemplate(ctx, admin, base, name, files); err != nil {
		return "", err
	}
	if templates.names == nil {
		templates.names = map[string]string{}
	}
	templates.names[base] = name
	return name, nil
}

// templateName changes with any migration, so an edited or new file never meets an old template. It also changes
// with the UTC month, because migrations create the change log partitions from the current month on.
func templateName(files fs.FS, now time.Time) (string, error) {
	names, err := fs.Glob(files, "*.sql")
	if err != nil {
		return "", err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%s\n", now.UTC().Format("2006-01"))
	for _, n := range names {
		body, err := fs.ReadFile(files, n)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s %d\n", n, len(body))
		h.Write(body)
	}
	return "tpl_" + hex.EncodeToString(h.Sum(nil))[:24], nil
}

// buildTemplate creates the template unless it exists. It migrates under another name and renames at the end, so a
// run that was killed halfway leaves nothing that would be copied.
func buildTemplate(ctx context.Context, admin *pgxpool.Pool, base, name string, files fs.FS) error {
	// The lock belongs to the session, so one connection holds it for the whole build.
	conn, err := admin.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", templateLockID); err != nil {
		return fmt.Errorf("lock: %w", err)
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", templateLockID)
	}()

	var exists bool
	if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", name).Scan(&exists); err != nil {
		return err
	}
	if exists {
		return nil
	}
	building := name + "_building"
	if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+building+" WITH (FORCE)"); err != nil {
		return err
	}
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+building); err != nil {
		return err
	}
	u, err := url.Parse(base)
	if err != nil {
		return err
	}
	u.Path = "/" + building
	owner, err := db.Connect(ctx, u.String(), "")
	if err != nil {
		return err
	}
	_, err = db.Migrate(ctx, owner, files)
	owner.Close()
	if err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	// Copying fails while anybody is connected to the source, so the template takes no connections.
	if _, err := conn.Exec(ctx, "ALTER DATABASE "+building+" WITH ALLOW_CONNECTIONS false"); err != nil {
		return err
	}
	return renameDatabase(ctx, conn, building, name)
}

// renameDatabase renames a database nobody can connect to any more. The sessions of a closed pool can take a moment to
// end; PostgreSQL itself waits about five seconds for them, and a loaded server can need longer than that.
func renameDatabase(ctx context.Context, conn interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, from, to string) error {
	var err error
	for range renameAttempts {
		_, err = conn.Exec(ctx, "ALTER DATABASE "+from+" RENAME TO "+to)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "55006" { // object_in_use
			break
		}
	}
	return err
}
