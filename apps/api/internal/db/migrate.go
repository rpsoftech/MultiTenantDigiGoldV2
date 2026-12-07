package db

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Arbitrary constant: serialises concurrent migrators across instances.
const migrationLockID int64 = 727_000_001

// ensureAppRole creates the application role when the cluster does not have it yet.
//
// Roles belong to the cluster, not to one database, but advisory locks belong to one database. Migrations of
// different databases on the same cluster (every test package has its own) are therefore not serialised by
// migrationLockID, and two of them can both see "no role" in 0002_tenancy.sql and both create it. The loser fails
// with a duplicate key on pg_authid_rolname_index.
//
// Creating the role here, in its own committed statement before any file runs, closes that race: the statement
// that loses waits for the winner, then swallows the duplicate. 0002 finds the role and skips its own step, so the
// applied file and its recorded checksum stay as they were. Keep the attributes the same as in 0002.
func ensureAppRole(ctx context.Context, conn *pgx.Conn) error {
	_, err := conn.Exec(ctx, `DO $$
BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = 'digigold_app') THEN
        CREATE ROLE digigold_app NOLOGIN NOSUPERUSER NOBYPASSRLS NOINHERIT;
    END IF;
EXCEPTION WHEN duplicate_object OR unique_violation THEN
    NULL; -- another migrator created it a moment ago
END $$`)
	return err
}

// Migrate applies every *.sql file in fsys that has not run yet, in filename order.
// Each file runs in its own transaction. A file that changed after it was applied is an error.
// It returns the versions applied by this call.
func Migrate(ctx context.Context, p *Pool, fsys fs.FS) ([]string, error) {
	files, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return nil, fmt.Errorf("migrate: list: %w", err)
	}
	sort.Strings(files)

	pc, err := p.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("migrate: acquire: %w", err)
	}
	// Detach the connection so its reset role never returns to the pool.
	conn := pc.Hijack()
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	// Migrations need owner rights, not the restricted application role.
	if _, err := conn.Exec(ctx, "RESET ROLE"); err != nil {
		return nil, fmt.Errorf("migrate: reset role: %w", err)
	}
	if err := ensureAppRole(ctx, conn); err != nil {
		return nil, fmt.Errorf("migrate: app role: %w", err)
	}
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", migrationLockID); err != nil {
		return nil, fmt.Errorf("migrate: lock: %w", err)
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", migrationLockID)
	}()

	// Hand written on purpose: schema_migrations is created here, so it is not in the schema sqlc reads.
	if _, err := conn.Exec(ctx, `CREATE TABLE IF NOT EXISTS schema_migrations (
		version    text PRIMARY KEY,
		checksum   text NOT NULL,
		applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return nil, fmt.Errorf("migrate: bookkeeping table: %w", err)
	}

	applied := map[string]string{}
	rows, err := conn.Query(ctx, "SELECT version, checksum FROM schema_migrations")
	if err != nil {
		return nil, fmt.Errorf("migrate: read state: %w", err)
	}
	for rows.Next() {
		var v, c string
		if err := rows.Scan(&v, &c); err != nil {
			rows.Close()
			return nil, err
		}
		applied[v] = c
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var done []string
	for _, name := range files {
		version := strings.TrimSuffix(name, ".sql")
		body, err := fs.ReadFile(fsys, name)
		if err != nil {
			return done, fmt.Errorf("migrate: read %s: %w", name, err)
		}
		sum := sha256.Sum256(body)
		checksum := hex.EncodeToString(sum[:])
		if old, ok := applied[version]; ok {
			if old != checksum {
				return done, fmt.Errorf("migrate: %s changed after it was applied", name)
			}
			continue
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			return done, fmt.Errorf("migrate: begin %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, string(body)); err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			return done, fmt.Errorf("migrate: apply %s: %w", name, err)
		}
		if _, err := tx.Exec(ctx, "INSERT INTO schema_migrations (version, checksum) VALUES ($1, $2)", version, checksum); err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
			return done, fmt.Errorf("migrate: record %s: %w", name, err)
		}
		if err := tx.Commit(ctx); err != nil {
			return done, fmt.Errorf("migrate: commit %s: %w", name, err)
		}
		done = append(done, version)
	}
	return done, nil
}
