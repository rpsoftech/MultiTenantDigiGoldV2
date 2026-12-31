package replay_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/replay"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/s3test"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// source is a database with shipped history, and its archive.
type source struct {
	db      *testutil.DB
	store   *archive.Memory
	shipper *changelog.Shipper
}

func exec(t *testing.T, d *testutil.DB, sql string, args ...any) {
	t.Helper()
	if _, err := d.Admin.Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

func queryInt(t *testing.T, d *testutil.DB, sql string, args ...any) int64 {
	t.Helper()
	var n int64
	if err := d.Admin.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// ship sends every finished entry to the archive, one transaction per file, so a row's history is spread over many
// files. The horizon covers every database of the server, so it waits for other tests' transactions to end.
func (s *source) ship(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		if _, err := s.shipper.Ship(context.Background()); err != nil {
			t.Fatal(err)
		}
		if queryInt(t, s.db, `SELECT count(*) FROM changelog.entries e, changelog.watermark w WHERE e.txid > w.txid`) == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("a transaction on the server stayed open for 30 s")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func newSource(t *testing.T) *source {
	t.Helper()
	d := testutil.NewDB(t)
	keys, err := secretbox.NewKeyring(map[string][]byte{"m1": bytes.Repeat([]byte{7}, secretbox.KeySize)}, "m1")
	if err != nil {
		t.Fatal(err)
	}
	store := archive.NewMemory()
	return &source{db: d, store: store, shipper: &changelog.Shipper{DB: d.App, Store: store, Keys: keys, MaxTx: 1,
		MaxBatches: 1000, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}}
}

// seed writes money, metal, secret holding and deleted rows of two tenants, each statement in its own transaction.
func seed(t *testing.T, d *testutil.DB) {
	t.Helper()
	a := d.SeedTenant(t, "Shop A", "a.example.test", "active").ID
	b := d.SeedTenant(t, "Shop B", "b.example.test", "active").ID
	exec(t, d, `INSERT INTO staff_users (email, platform_role, password_hash) VALUES ('ops@platform.test', 'support', 'h')`)
	exec(t, d, `INSERT INTO staff_users (tenant_id, email, role, password_hash) VALUES ($1, 'o@a.test', 'owner', 'h')`, a)
	cust := d.SeedCustomer(t, a, "9000000001")
	d.SeedCustomer(t, b, "9000000002")
	exec(t, d, `INSERT INTO pricing_settings (tenant_id, metal, margin_value) VALUES ($1, 'gold', 12345)`, a)
	exec(t, d, `INSERT INTO wallets (tenant_id, customer_id, metal) VALUES ($1, $2, 'gold')`, a, cust)
	exec(t, d, `INSERT INTO rate_quotes (tenant_id, customer_id, metal, price_mode, base_rate_paise_g, margin_paise_g,
		gst_paise_g, final_rate_paise_g, amount_paise, quantity_mg, expires_at)
		VALUES ($1, $2, 'gold', 'dynamic', 700000, 1000, 2100, 703100, 878875, 1250, now() + interval '150 seconds')`, a, cust)
	exec(t, d, `INSERT INTO transactions (tenant_id, customer_id, wallet_id, type, amount_paise, quantity_mg, rate_paise_g, ip, idempotency_key)
		SELECT $1, $2, w.id, (enum_range(NULL::txn_type_t))[1], 9007199254740993, 1250, 703100, '10.0.0.1', 'k1' FROM wallets w`, a, cust)
	exec(t, d, `INSERT INTO ledger_entries (tenant_id, wallet_id, transaction_id, metal, quantity_mg, amount_paise)
		SELECT $1, wallet_id, id, 'gold', 1250, 878875 FROM transactions`, a)
	exec(t, d, `INSERT INTO api_keys (tenant_id, name, prefix, key_hash, scopes)
		VALUES ($1, 'erp', 'abcd1234', sha256('k'), '{rates:read}')`, a)
	exec(t, d, `INSERT INTO provider_configs (tenant_id, kind, provider, key_id, wrapped_dek, ciphertext)
		VALUES ($1, 'sms', 'test', 'k', '\x01', '\x02')`, a)
	exec(t, d, `INSERT INTO withdrawal_requests (tenant_id, customer_id, wallet_id, quantity_mg, payout_type, otp_hash, otp_expires_at)
		SELECT $1, $2, id, 100, 'cash', 'h', now() FROM wallets`, a, cust)
	exec(t, d, `INSERT INTO counter_credit_requests (tenant_id, customer_id, staff_id, metal, amount_paise, quote_id,
		otp_hash, otp_expires_at, idempotency_key)
		SELECT $1, $2, s.id, 'gold', 1000, q.id, 'h', now(), 'c1' FROM staff_users s, rate_quotes q WHERE s.tenant_id = $1`, a, cust)
	exec(t, d, `INSERT INTO support_tickets (tenant_id, tenant_uuid, customer_id, customer_uuid, raised_to, subject, idempotency_key)
		SELECT $1, t.uuid, c.id, c.uuid, 'tenant', 'Help', 'k1' FROM tenants t, customers c WHERE t.id = $1 AND c.id = $2`, a, cust)
	exec(t, d, `INSERT INTO support_ticket_messages (tenant_id, ticket_id, raised_to, author_type, author_customer_id,
		author_uuid, body, idempotency_key)
		SELECT $1, id, 'tenant', 'customer', customer_id, customer_uuid, 'private words', 'k1' FROM support_tickets`, a)

	// One row changed several times, and one removed again.
	for _, name := range []string{"Asha", "Asha B", "Asha C"} {
		exec(t, d, `UPDATE customers SET first_name = $1 WHERE id = $2`, name, cust)
	}
	exec(t, d, `UPDATE transactions SET status = 'completed', completed_at = now()`)
	exec(t, d, `INSERT INTO tenant_domains (tenant_id, domain) VALUES ($1, 'gone.example.test')`, a)
	exec(t, d, `DELETE FROM tenant_domains WHERE domain = 'gone.example.test'`)
}

// emptyDB creates a database with nothing in it on the source's server.
func emptyDB(t *testing.T, d *testutil.DB) string {
	t.Helper()
	name := "replay_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	exec(t, d, "CREATE DATABASE "+name+" TEMPLATE template0")
	admin := os.Getenv("TEST_DATABASE_URL")
	t.Cleanup(func() {
		ctx := context.Background()
		c, err := pgx.Connect(ctx, admin)
		if err != nil {
			return
		}
		defer c.Close(ctx)
		_, _ = c.Exec(ctx, "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)")
	})
	u, err := url.Parse(d.URL)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}

func (s *source) options(target string) replay.Options {
	return replay.Options{SourceURL: s.db.URL, TargetURL: target, Store: s.store, Keys: s.shipper.Keys,
		Migrations: os.DirFS(testutil.MigrationsDir()), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func connect(t *testing.T, url string) *pgx.Conn {
	t.Helper()
	c, err := pgx.Connect(context.Background(), url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	return c
}

func isEmpty(t *testing.T, url string) bool {
	t.Helper()
	var n int
	if err := connect(t, url).QueryRow(context.Background(),
		`SELECT count(*) FROM pg_tables WHERE schemaname IN ('public', 'changelog')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n == 0
}

type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func dump(t *testing.T, q querier, table, key string, dropped []string) []string {
	t.Helper()
	rows, err := q.Query(context.Background(), "SELECT (to_jsonb(t) - $1::text[])::text FROM "+
		pgx.Identifier{"public", table}.Sanitize()+" t ORDER BY "+pgx.Identifier{key}.Sanitize()+"::text", dropped)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Every logged table of the rebuilt database holds the same rows as the source, apart from the secrets the log drops.
func TestReplayRebuildsTheLoggedTables(t *testing.T) {
	s := newSource(t)
	seed(t, s.db)
	s.ship(t)
	target := emptyDB(t, s.db)

	res, err := replay.Run(context.Background(), s.options(target))
	if err != nil {
		t.Fatal(err)
	}
	if res.Unshipped != 0 || res.Files < 10 || res.Entries != int(queryInt(t, s.db, `SELECT count(*) FROM changelog.entries`)) {
		t.Fatalf("result = %+v", res)
	}

	c := connect(t, target)
	rows, err := s.db.Admin.Query(context.Background(),
		`SELECT table_name, key_column, dropped_columns FROM changelog.tracked_tables ORDER BY table_name`)
	if err != nil {
		t.Fatal(err)
	}
	type tracked struct {
		Table, Key string
		Dropped    []string
	}
	tables, err := pgx.CollectRows(rows, pgx.RowToStructByPos[tracked])
	if err != nil {
		t.Fatal(err)
	}
	total := 0
	for _, tb := range tables {
		want := dump(t, s.db.Admin, tb.Table, tb.Key, tb.Dropped)
		got := dump(t, c, tb.Table, tb.Key, tb.Dropped)
		if !slices.Equal(want, got) {
			t.Errorf("%s differs:\n source %v\n target %v", tb.Table, want, got)
		}
		total += len(got)
		for _, col := range tb.Dropped {
			var n int
			if err := c.QueryRow(context.Background(), "SELECT count(*) FROM "+pgx.Identifier{"public", tb.Table}.Sanitize()+
				" WHERE "+pgx.Identifier{col}.Sanitize()+" IS NOT NULL").Scan(&n); err != nil {
				t.Fatal(err)
			}
			if n != 0 {
				t.Errorf("%s.%s holds %d values, the log drops it", tb.Table, col, n)
			}
		}
	}
	if total != res.Rows || total < 17 {
		t.Errorf("%d rows in the target, result says %d", total, res.Rows)
	}

	// Ids were restored and the sequences moved past them, so the copy takes new rows.
	if _, err := c.Exec(context.Background(), `INSERT INTO tenants (name) VALUES ('New')`); err != nil {
		t.Errorf("insert after replay: %v", err)
	}
}

func TestReplayRefusesTheSourceAndTheLiveDatabase(t *testing.T) {
	s := newSource(t)
	seed(t, s.db)
	s.ship(t)

	o := s.options(s.db.URL)
	if _, err := replay.Run(context.Background(), o); !errors.Is(err, replay.ErrLiveTarget) {
		t.Errorf("target = source: %v", err)
	}
	// The source is a copy and the target is the live database, still empty of nothing but refused by name.
	live := emptyDB(t, s.db)
	o = s.options(live)
	o.LiveURL = live
	if _, err := replay.Run(context.Background(), o); !errors.Is(err, replay.ErrLiveTarget) {
		t.Errorf("target = live: %v", err)
	}
	if !isEmpty(t, live) {
		t.Error("a refused target was written to")
	}
}

func TestReplayRefusesANonEmptyTarget(t *testing.T) {
	s := newSource(t)
	seed(t, s.db)
	s.ship(t)

	for name, stmt := range map[string]string{
		"table":    "CREATE TABLE keep (id int)",
		"schema":   "CREATE SCHEMA other",
		"function": "CREATE FUNCTION f() RETURNS int LANGUAGE sql AS 'SELECT 1'",
		"type":     "CREATE TYPE e AS ENUM ('a')",
	} {
		target := emptyDB(t, s.db)
		if _, err := connect(t, target).Exec(context.Background(), stmt); err != nil {
			t.Fatal(err)
		}
		if _, err := replay.Run(context.Background(), s.options(target)); !errors.Is(err, replay.ErrTargetNotEmpty) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Another master key passes every file check and then cannot open the tenant's key.
func TestReplayStopsOnTheWrongMasterKey(t *testing.T) {
	s := newSource(t)
	seed(t, s.db)
	s.ship(t)
	target := emptyDB(t, s.db)

	o := s.options(target)
	other, err := secretbox.NewKeyring(map[string][]byte{"m1": bytes.Repeat([]byte{8}, secretbox.KeySize)}, "m1")
	if err != nil {
		t.Fatal(err)
	}
	o.Keys = other
	if _, err := replay.Run(context.Background(), o); !errors.Is(err, secretbox.ErrOpen) {
		t.Fatalf("got %v, want %v", err, secretbox.ErrOpen)
	}
	if !isEmpty(t, target) {
		t.Error("the target was written to")
	}
}

// The live database is gone and the source is a copy: the error names the live database, and without it the replay runs.
func TestReplayWithoutTheLiveDatabase(t *testing.T) {
	s := newSource(t)
	seed(t, s.db)
	s.ship(t)
	o := s.options(emptyDB(t, s.db))
	o.LiveURL = "postgres://nobody@127.0.0.1:1/gone?connect_timeout=2"
	if _, err := replay.Run(context.Background(), o); err == nil || !strings.Contains(err.Error(), "connect live database") {
		t.Fatalf("got %v", err)
	}
	o.LiveURL = ""
	if _, err := replay.Run(context.Background(), o); err != nil {
		t.Fatal(err)
	}
}

// The same archive is read from a bucket of an S3 compatible store.
func TestReplayReadsFromABucket(t *testing.T) {
	opts, _ := s3test.Bucket(t)
	bucket, err := archive.NewS3(opts)
	if err != nil {
		t.Fatal(err)
	}
	s := newSource(t)
	seed(t, s.db)
	s.ship(t)
	ctx := context.Background()
	keys, err := s.store.List(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		body, err := s.store.Get(ctx, k)
		if err != nil {
			t.Fatal(err)
		}
		if err := bucket.Put(ctx, k, body); err != nil {
			t.Fatal(err)
		}
	}
	o := s.options(emptyDB(t, s.db))
	o.Store = bucket
	res, err := replay.Run(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != len(keys) || res.Rows == 0 {
		t.Fatalf("result = %+v, %d files", res, len(keys))
	}
}

// A missing file, a changed file and a file no longer listed each stop the replay before the target is touched.
func TestReplayStopsOnMissingChangedAndUnlistedFiles(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		damage func(t *testing.T, s *source, object string)
		want   error
	}{
		"missing": {func(t *testing.T, s *source, object string) {
			if err := s.store.Delete(ctx, object); err != nil {
				t.Fatal(err)
			}
		}, replay.ErrMissingFile},
		"changed": {func(t *testing.T, s *source, object string) {
			body, err := s.store.Get(ctx, object)
			if err != nil {
				t.Fatal(err)
			}
			body[len(body)-1] ^= 1
			if err := s.store.Put(ctx, object, body); err != nil {
				t.Fatal(err)
			}
		}, replay.ErrBadFile},
		"unlisted": {func(t *testing.T, s *source, object string) {
			exec(t, s.db, `DELETE FROM changelog.shipments WHERE object_key = $1`, object)
		}, replay.ErrGap},
	} {
		// The file that carries a middle version of the customer, and the one that carries the last write of all.
		for where, pick := range map[string]string{
			"middle": `SELECT s.object_key FROM changelog.shipments s JOIN changelog.entries e ON e.txid = s.txid_from
				WHERE e.table_name = 'customers' AND e.row_version = 3`,
			"last": `SELECT object_key FROM changelog.shipments ORDER BY txid_to DESC LIMIT 1`,
		} {
			t.Run(name+"/"+where, func(t *testing.T) {
				s := newSource(t)
				seed(t, s.db)
				s.ship(t)
				var object string
				if err := s.db.Admin.QueryRow(ctx, pick).Scan(&object); err != nil {
					t.Fatal(err)
				}
				tc.damage(t, s, object)
				target := emptyDB(t, s.db)
				if _, err := replay.Run(ctx, s.options(target)); !errors.Is(err, tc.want) {
					t.Fatalf("got %v, want %v", err, tc.want)
				}
				if !isEmpty(t, target) {
					t.Error("the target was written to")
				}
			})
		}
	}
}

// Entries that still wait to be shipped are not a gap: the target holds the last shipped state and the result counts
// what it does not have.
func TestReplayLeavesOutUnshippedEntries(t *testing.T) {
	s := newSource(t)
	seed(t, s.db)
	s.ship(t)
	exec(t, s.db, `UPDATE customers SET first_name = 'Later' WHERE phone = '9000000001'`)
	s.db.SeedCustomer(t, queryInt(t, s.db, `SELECT min(id) FROM tenants`), "9000000003")

	target := emptyDB(t, s.db)
	res, err := replay.Run(context.Background(), s.options(target))
	if err != nil {
		t.Fatal(err)
	}
	if res.Unshipped != 2 {
		t.Errorf("unshipped = %d, want 2", res.Unshipped)
	}
	var names []string
	rows, err := connect(t, target).Query(context.Background(),
		`SELECT coalesce(first_name, '') FROM customers ORDER BY phone`)
	if err != nil {
		t.Fatal(err)
	}
	if names, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(names, []string{"Asha C", ""}) {
		t.Errorf("customers = %q", names)
	}
}
