package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Dumper writes a consistent dump of the whole database. It must run as a role that sees every row (the owner, or a
// role with BYPASSRLS): the application role is held back by row-level security and would dump nothing.
type Dumper interface {
	Dump(ctx context.Context) ([]byte, error)
}

// Restorer proves a dump can be restored. The production adapter restores into a scratch database; the check
// must never touch the live one.
type Restorer interface {
	// Check restores dump into a scratch place and returns what it found, or an error when it cannot be restored.
	Check(ctx context.Context, dump []byte) (RestoreReport, error)
}

// RestoreReport says what a restore check found.
type RestoreReport struct {
	// Entries is how many objects (tables, indexes, rows blocks) the dump holds.
	Entries int
	// Detail is a short human note, never data.
	Detail string
}

// PgDump runs pg_dump in custom format (-Fc, compressed and restorable one table at a time).
type PgDump struct {
	// Bin is the pg_dump executable. "pg_dump" when empty.
	Bin string
	// URL is the connection string of the backup role. It reaches pg_dump through PG* environment variables, never
	// through the command line, so the password is not in the process list.
	URL string
}

func (p PgDump) Dump(ctx context.Context) ([]byte, error) {
	bin := p.Bin
	if bin == "" {
		bin = "pg_dump"
	}
	if p.URL == "" {
		return nil, errors.New("backup: no database url for pg_dump")
	}
	var out, stderr bytes.Buffer
	env, err := pgEnv(p.URL)
	if err != nil {
		return nil, err
	}
	// The rights stay in the dump: without them digigold_app can read nothing in a restored database, and the
	// migrations that gave them count as applied, so nothing gives them again.
	cmd := exec.CommandContext(ctx, bin, "--format=custom", "--no-owner")
	cmd.Env, cmd.Stdout, cmd.Stderr = env, &out, &stderr
	if err := cmd.Run(); err != nil {
		// pg_dump's message can echo the connection string; keep only that it failed and its last line.
		return nil, fmt.Errorf("backup: pg_dump failed: %w: %s", err, redact(lastLine(stderr.String()), p.URL))
	}
	return out.Bytes(), nil
}

// PgRestore restores a custom format dump into a scratch database with pg_restore. ScratchURL must name a database
// that exists only for this check and is emptied before each run (every schema is dropped); it must never be the live one.
// Before it drops anything, Check compares the scratch database with the live ones by asking the server, and refuses
// when they are one database or when it cannot tell.
type PgRestore struct {
	Bin        string // pg_restore executable; "pg_restore" when empty
	ScratchURL string
	LiveURL    string // the database of the api; required
	DumpURL    string // the database the backups are taken from, when set
}

func (p PgRestore) Check(ctx context.Context, dump []byte) (RestoreReport, error) {
	bin := p.Bin
	if bin == "" {
		bin = "pg_restore"
	}
	if p.ScratchURL == "" {
		return RestoreReport{}, errors.New("backup: no scratch database url for the restore check")
	}
	// Without a name the connection would go to the default database, which is then emptied.
	if databaseName(p.ScratchURL) == "" {
		return RestoreReport{}, errors.New("backup: the scratch database url must end in /<database name>")
	}
	// These parameters move the connection that empties the database away from the one pg_restore is given.
	if u, err := url.Parse(p.ScratchURL); err != nil || hasAny(u.Query(), "host", "hostaddr", "port", "dbname", "service") {
		return RestoreReport{}, errors.New("backup: the scratch database url must name the server and database before the ?")
	}
	if p.LiveURL == "" {
		return RestoreReport{}, errors.New("backup: the restore check needs the live database url to compare with")
	}
	var list, stderr bytes.Buffer
	ls := exec.CommandContext(ctx, bin, "--list")
	ls.Stdin, ls.Stdout, ls.Stderr = bytes.NewReader(dump), &list, &stderr
	if err := ls.Run(); err != nil {
		return RestoreReport{}, fmt.Errorf("backup: pg_restore --list failed: %w: %s", err, redact(lastLine(stderr.String()), p.ScratchURL))
	}
	entries := 0
	for _, l := range strings.Split(list.String(), "\n") {
		if l != "" && !strings.HasPrefix(l, ";") {
			entries++
		}
	}
	stderr.Reset()
	env, err := pgEnv(p.ScratchURL)
	if err != nil {
		return RestoreReport{}, err
	}
	if err := emptyDatabase(ctx, p.ScratchURL, p.LiveURL, p.DumpURL); err != nil {
		return RestoreReport{}, err
	}
	// pg_restore connects to a database only when it is named; PGDATABASE alone would write the script to stdout.
	rs := exec.CommandContext(ctx, bin, "--dbname="+databaseName(p.ScratchURL), "--no-owner", "--no-privileges", "--exit-on-error")
	rs.Env, rs.Stdin, rs.Stderr = env, bytes.NewReader(dump), &stderr
	if err := rs.Run(); err != nil {
		return RestoreReport{}, fmt.Errorf("backup: pg_restore failed: %w: %s", err, redact(lastLine(stderr.String()), p.ScratchURL))
	}
	return RestoreReport{Entries: entries, Detail: "restored into the scratch database"}, nil
}

// emptyDatabase drops every schema the connected role owns and leaves an empty public schema. "pg_restore --clean"
// cannot do this: it fails on the partitioned tables of a database that already holds a restored copy.
// Nothing is dropped unless dbURL is shown to be a different database from every one of liveURLs (empty ones are
// skipped). The comparison runs on the connection that drops, so both see the same server.
func emptyDatabase(ctx context.Context, dbURL string, liveURLs ...string) error {
	fail := func(err error) error {
		return fmt.Errorf("backup: empty the scratch database: %s", redact(err.Error(), dbURL))
	}
	conn, err := pgx.Connect(ctx, dbURL)
	if err != nil {
		return fail(err)
	}
	defer conn.Close(context.WithoutCancel(ctx))
	for _, live := range liveURLs {
		if live == "" {
			continue
		}
		same, err := sameDatabase(ctx, conn, live)
		if err != nil {
			return fmt.Errorf("backup: cannot tell the scratch database from the live one, so it is not emptied: %s",
				redact(redact(err.Error(), live), dbURL))
		}
		if same {
			return errors.New("backup: the scratch database is the live database: it is not emptied")
		}
	}
	rows, err := conn.Query(ctx, `SELECT nspname FROM pg_namespace
		WHERE nspname !~ '^pg_' AND nspname <> 'information_schema' AND pg_has_role(nspowner, 'USAGE')`)
	if err != nil {
		return fail(err)
	}
	schemas, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fail(err)
	}
	for _, s := range schemas {
		if _, err := conn.Exec(ctx, "DROP SCHEMA "+pgx.Identifier{s}.Sanitize()+" CASCADE"); err != nil {
			return fail(err)
		}
	}
	if _, err := conn.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS public"); err != nil {
		return fail(err)
	}
	return nil
}

// sameDatabase holds an advisory lock through otherURL and tries it on target. Advisory locks belong to one database,
// so this holds whatever host name, address or login the two connection strings use. The lock is a transaction lock,
// which also stays on one server connection behind a transaction pooler.
func sameDatabase(ctx context.Context, target *pgx.Conn, otherURL string) (bool, error) {
	other, err := pgx.Connect(ctx, otherURL)
	if err != nil {
		return false, err
	}
	defer other.Close(context.WithoutCancel(ctx))
	tx, err := other.Begin(ctx)
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()

	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return false, err
	}
	key := int64(binary.BigEndian.Uint64(b[:]))
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", key); err != nil {
		return false, err
	}
	var free bool
	if err := target.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock($1)", key).Scan(&free); err != nil {
		return false, err
	}
	return !free, nil
}

func hasAny(q url.Values, keys ...string) bool {
	for _, k := range keys {
		if q.Has(k) {
			return true
		}
	}
	return false
}

func databaseName(rawURL string) string {
	u, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(u.Path, "/")
}

// pgEnv turns a postgres:// URL into the libpq environment variables, added to the current environment.
func pgEnv(rawURL string) ([]string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Hostname() == "" {
		return nil, errors.New("backup: the database url is not a postgres:// url")
	}
	env := append(os.Environ(), "PGHOST="+u.Hostname(), "PGDATABASE="+strings.TrimPrefix(u.Path, "/"))
	if p := u.Port(); p != "" {
		env = append(env, "PGPORT="+p)
	}
	if u.User != nil {
		env = append(env, "PGUSER="+u.User.Username())
		if pw, ok := u.User.Password(); ok {
			env = append(env, "PGPASSWORD="+pw)
		}
	}
	if m := u.Query().Get("sslmode"); m != "" {
		env = append(env, "PGSSLMODE="+m)
	}
	// verify-ca and verify-full need it for a server signed by its provider's own CA.
	if c := u.Query().Get("sslrootcert"); c != "" {
		env = append(env, "PGSSLROOTCERT="+c)
	}
	return env, nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		s = s[i+1:]
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

func redact(s, secret string) string {
	if secret == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "[url]")
}

// FakeDumper returns Data, or Err. It is the fake for tests.
type FakeDumper struct {
	Data []byte
	Err  error
	// Calls counts the dumps taken.
	Calls int
}

func (f *FakeDumper) Dump(context.Context) ([]byte, error) {
	f.Calls++
	if f.Err != nil {
		return nil, f.Err
	}
	return append([]byte(nil), f.Data...), nil
}

// FakeRestorer accepts a dump when it equals Want (any dump when Want is nil), and fails with Err otherwise. It is
// the fake for tests.
type FakeRestorer struct {
	Want  []byte
	Err   error
	Calls int
}

func (f *FakeRestorer) Check(_ context.Context, dump []byte) (RestoreReport, error) {
	f.Calls++
	if f.Err != nil {
		return RestoreReport{}, f.Err
	}
	if f.Want != nil && !bytes.Equal(f.Want, dump) {
		return RestoreReport{}, errors.New("backup: restored dump differs from the original")
	}
	return RestoreReport{Entries: 1, Detail: "fake restore"}, nil
}
