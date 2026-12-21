package changelog_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

func masterKeys(t testing.TB, fill byte) *secretbox.Keyring {
	t.Helper()
	k, err := secretbox.NewKeyring(map[string][]byte{"m1": bytes.Repeat([]byte{fill}, secretbox.KeySize)}, "m1")
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func newShipper(t testing.TB, d *testutil.DB, store archive.Store) *changelog.Shipper {
	return &changelog.Shipper{DB: d.App, Store: store, Keys: masterKeys(t, 7), Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
}

func tenantUUID(t testing.TB, d *testutil.DB, id int64) string {
	t.Helper()
	var u string
	if err := d.Admin.QueryRow(context.Background(), `SELECT uuid::text FROM tenants WHERE id = $1`, id).Scan(&u); err != nil {
		t.Fatal(err)
	}
	return u
}

// waitHorizon waits until every transaction that wrote an entry so far has ended, everywhere on the server. The
// horizon (pg_snapshot_xmin) covers every database of the server, so tests of other packages running at the same time
// can hold it back for a moment.
func waitHorizon(t *testing.T, d *testutil.DB) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for {
		var past bool
		if err := d.Admin.QueryRow(context.Background(), `SELECT pg_snapshot_xmin(pg_current_snapshot()) >
			COALESCE((SELECT max(txid) FROM changelog.entries), '0'::xid8)`).Scan(&past); err != nil {
			t.Fatal(err)
		}
		if past {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("a transaction on the server stayed open for 30 s")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func addCustomer(t *testing.T, d *testutil.DB, tenant int64, phone string) {
	t.Helper()
	mustExec(t, d, `INSERT INTO customers (tenant_id, phone) VALUES ($1, $2)`, tenant, phone)
}

// loggedIDs lists the entry ids of a tenant, read as the owner.
func loggedIDs(t *testing.T, d *testutil.DB, tenant int64) []int64 {
	t.Helper()
	rows, err := d.Admin.Query(context.Background(), `SELECT id FROM changelog.entries WHERE tenant_id = $1 ORDER BY id`, tenant)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func watermark(t *testing.T, d *testutil.DB) int64 {
	t.Helper()
	var w int64
	if err := d.Admin.QueryRow(context.Background(), `SELECT txid::text::bigint FROM changelog.watermark`).Scan(&w); err != nil {
		t.Fatal(err)
	}
	return w
}

func count(t *testing.T, d *testutil.DB, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := d.Admin.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// shippedIDs opens every archive file of a tenant and returns the entry ids in it, in file order.
func shippedIDs(t *testing.T, s *changelog.Shipper, store archive.Store, tenant int64, uuid string) []int64 {
	t.Helper()
	ctx := context.Background()
	keys, err := store.List(ctx, "changelog/"+uuid+"/")
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) == 0 {
		return nil
	}
	tk, err := s.TenantKey(ctx, tenant)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, k := range keys {
		b, err := store.Get(ctx, k)
		if err != nil {
			t.Fatal(err)
		}
		got, err := changelog.OpenFile(tk, uuid, k, b)
		if err != nil {
			t.Fatalf("open %s: %v", k, err)
		}
		for _, e := range got {
			if e.TenantID != tenant {
				t.Errorf("%s holds an entry of tenant %d", k, e.TenantID)
			}
			ids = append(ids, e.ID)
		}
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}

// Shipping copies every finished entry to one verified, encrypted file per tenant and month, records each file and
// moves the watermark. A second run ships nothing; a new write ships on the next run.
func TestShipWritesVerifiedEncryptedFiles(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	a, b := newTenant(t, d, "Shop A"), newTenant(t, d, "Shop B")
	addCustomer(t, d, a, "9876540001")
	addCustomer(t, d, a, "9876540002")
	addCustomer(t, d, b, "9876540003")
	mustExec(t, d, `INSERT INTO staff_users (email, platform_role, password_hash) VALUES ('ops@platform.test', 'support', 'h')`)

	store := archive.NewMemory()
	s := newShipper(t, d, store)
	waitHorizon(t, d)
	res, err := s.Ship(ctx)
	if err != nil {
		t.Fatal(err)
	}
	total := count(t, d, `SELECT count(*) FROM changelog.entries`)
	if res.Entries != total || res.Files != 3 {
		t.Fatalf("shipped %d entries in %d files, want %d entries in 3 files (A, B, platform)", res.Entries, res.Files, total)
	}
	var maxTx int64
	if err := d.Admin.QueryRow(ctx, `SELECT max(txid::text::bigint) FROM changelog.entries`).Scan(&maxTx); err != nil {
		t.Fatal(err)
	}
	if w := watermark(t, d); w != maxTx || res.Watermark != maxTx {
		t.Fatalf("watermark %d (result %d), want %d", w, res.Watermark, maxTx)
	}

	for _, tc := range []struct {
		id   int64
		uuid string
	}{{a, tenantUUID(t, d, a)}, {b, tenantUUID(t, d, b)}, {0, "platform"}} {
		got, want := shippedIDs(t, s, store, tc.id, tc.uuid), loggedIDs(t, d, tc.id)
		if fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("tenant %d: shipped %v, logged %v", tc.id, got, want)
		}
	}

	// The files are sealed: no phone number or email is readable in them, and each is recorded with its checksum.
	keys, _ := store.List(ctx, "")
	for _, k := range keys {
		body, _ := store.Get(ctx, k)
		for _, plain := range []string{"9876540001", "9876540003", "ops@platform.test"} {
			if bytes.Contains(body, []byte(plain)) {
				t.Errorf("%s holds %q in the clear", k, plain)
			}
		}
		sum := sha256.Sum256(body)
		if n := count(t, d, `SELECT count(*) FROM changelog.shipments WHERE object_key = $1 AND sha256 = $2 AND size_bytes = $3`,
			k, hex.EncodeToString(sum[:]), len(body)); n != 1 {
			t.Errorf("%s is not recorded with its checksum and size", k)
		}
	}
	if n := count(t, d, `SELECT count(*) FROM changelog.shipments`); n != 3 {
		t.Fatalf("%d shipments recorded, want 3", n)
	}

	if res, err := s.Ship(ctx); err != nil || res.Entries != 0 || res.Files != 0 {
		t.Fatalf("a second run shipped %+v, %v", res, err)
	}
	addCustomer(t, d, b, "9876540004")
	waitHorizon(t, d)
	res, err = s.Ship(ctx)
	if err != nil || res.Entries != 1 || res.Files != 1 {
		t.Fatalf("the new write shipped as %+v, %v", res, err)
	}
	if got, want := shippedIDs(t, s, store, b, tenantUUID(t, d, b)), loggedIDs(t, d, b); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("tenant B after the second write: shipped %v, logged %v", got, want)
	}
	// The hot copy keeps every row: shipping deletes nothing.
	if n := count(t, d, `SELECT count(*) FROM changelog.entries`); n != total+1 {
		t.Fatalf("%d entries left in the database, want %d", n, total+1)
	}
}

// A transaction that is still running holds the watermark below it, so a later transaction that committed first is
// not shipped ahead of it. Once it commits, both ship.
func TestShipWaitsForOpenTransactions(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	a := newTenant(t, d, "Shop A")
	store := archive.NewMemory()
	s := newShipper(t, d, store)
	waitHorizon(t, d)
	if _, err := s.Ship(ctx); err != nil { // ships the tenant insert
		t.Fatal(err)
	}
	before := watermark(t, d)

	slow, err := d.Admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer slow.Rollback(ctx)
	if _, err := slow.Exec(ctx, `INSERT INTO customers (tenant_id, phone) VALUES ($1, '9876541001')`, a); err != nil {
		t.Fatal(err)
	}
	addCustomer(t, d, a, "9876541002") // commits after the slow one started

	res, err := s.Ship(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if res.Entries != 0 || watermark(t, d) != before {
		t.Fatalf("shipped %d entries past a running transaction (watermark %d, was %d)", res.Entries, watermark(t, d), before)
	}
	if err := slow.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	waitHorizon(t, d)
	res, err = s.Ship(ctx)
	if err != nil || res.Entries != 2 {
		t.Fatalf("after the commit shipped %+v, %v; want both entries", res, err)
	}
	if got, want := shippedIDs(t, s, store, a, tenantUUID(t, d, a)), loggedIDs(t, d, a); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("shipped %v, logged %v", got, want)
	}
}

// A batch never splits a transaction, so the watermark never sits in the middle of one.
func TestShipKeepsTransactionsWhole(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	a := newTenant(t, d, "Shop A")
	mustExec(t, d, `INSERT INTO customers (tenant_id, phone) SELECT $1, '98765420' || lpad(g::text, 2, '0') FROM generate_series(1, 5) g`, a)
	mustExec(t, d, `INSERT INTO customers (tenant_id, phone) SELECT $1, '98765421' || lpad(g::text, 2, '0') FROM generate_series(1, 3) g`, a)
	store := archive.NewMemory()
	s := newShipper(t, d, store)
	s.MaxTx, s.MaxBatches = 1, 1
	waitHorizon(t, d)
	for _, want := range []int{1, 5, 3, 0} { // the tenant insert, then each statement's transaction
		res, err := s.Ship(ctx)
		if err != nil || res.Entries != want {
			t.Fatalf("batch shipped %+v, %v; want %d entries", res, err, want)
		}
	}
	if got, want := shippedIDs(t, s, store, a, tenantUUID(t, d, a)), loggedIDs(t, d, a); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("shipped %v, logged %v", got, want)
	}
}

// A file opens only with its own tenant's key, under its own name.
func TestArchiveFileOpensOnlyForItsTenantAndName(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	a, b := newTenant(t, d, "Shop A"), newTenant(t, d, "Shop B")
	addCustomer(t, d, a, "9876543001")
	addCustomer(t, d, b, "9876543002")
	store := archive.NewMemory()
	s := newShipper(t, d, store)
	waitHorizon(t, d)
	if _, err := s.Ship(ctx); err != nil {
		t.Fatal(err)
	}
	ua, ub := tenantUUID(t, d, a), tenantUUID(t, d, b)
	keysA, _ := store.List(ctx, "changelog/"+ua+"/")
	keysB, _ := store.List(ctx, "changelog/"+ub+"/")
	if len(keysA) != 1 || len(keysB) != 1 {
		t.Fatalf("files: A %v, B %v", keysA, keysB)
	}
	fileA, _ := store.Get(ctx, keysA[0])
	ka, _ := s.TenantKey(ctx, a)
	kb, _ := s.TenantKey(ctx, b)
	if _, err := changelog.OpenFile(ka, ua, keysA[0], fileA); err != nil {
		t.Fatalf("A's file does not open for A: %v", err)
	}
	if _, err := changelog.OpenFile(kb, ub, keysB[0], fileA); !errors.Is(err, secretbox.ErrOpen) {
		t.Errorf("A's file opened as B's: %v", err)
	}
	if _, err := changelog.OpenFile(ka, ua, keysB[0], fileA); !errors.Is(err, secretbox.ErrOpen) {
		t.Errorf("A's file opened under another name: %v", err)
	}
	if _, err := changelog.OpenFile(ka, ub, keysA[0], fileA); !errors.Is(err, secretbox.ErrOpen) {
		t.Errorf("A's file opened for another tenant uuid: %v", err)
	}
	if _, err := changelog.OpenFile(ka, ua, keysA[0], []byte("not a file")); !errors.Is(err, changelog.ErrBadFile) {
		t.Errorf("garbage: %v", err)
	}
}

// Each tenant's archive key is created once, sealed by the master keys, and found again by a fresh shipper. Without
// the right master key it does not open.
func TestTenantArchiveKeyIsSealedAndStable(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	a := newTenant(t, d, "Shop A")
	addCustomer(t, d, a, "9876544001")
	store := archive.NewMemory()
	waitHorizon(t, d)
	if _, err := newShipper(t, d, store).Ship(ctx); err != nil {
		t.Fatal(err)
	}
	addCustomer(t, d, a, "9876544002")
	fresh := newShipper(t, d, store)
	waitHorizon(t, d)
	if _, err := fresh.Ship(ctx); err != nil {
		t.Fatal(err)
	}
	if n := count(t, d, `SELECT count(*) FROM changelog.tenant_keys WHERE tenant_id = $1 AND key_id = 'm1'`, a); n != 1 {
		t.Fatalf("%d archive keys for tenant A, want 1 sealed by m1", n)
	}
	if got, want := shippedIDs(t, fresh, store, a, tenantUUID(t, d, a)), loggedIDs(t, d, a); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("a fresh shipper reads %v, logged %v", got, want)
	}
	wrong := newShipper(t, d, store)
	wrong.Keys = masterKeys(t, 9)
	if _, err := wrong.TenantKey(ctx, a); !errors.Is(err, secretbox.ErrOpen) {
		t.Fatalf("the tenant key opened under the wrong master key: %v", err)
	}
}

// corrupting returns other bytes than it was given, as a bad disk or a tampered object would.
type corrupting struct{ archive.Store }

func (c corrupting) Get(ctx context.Context, key string) ([]byte, error) {
	b, err := c.Store.Get(ctx, key)
	if err == nil && len(b) > 0 {
		b[len(b)-1] ^= 1
	}
	return b, err
}

// lockedBuffer is a log sink that a job goroutine and the test can share.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// A file that does not read back as written is not recorded, the watermark stays, and an alert is logged, so the
// next run ships the same entries again.
func TestShipVerifyFailureKeepsTheWatermark(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	a := newTenant(t, d, "Shop A")
	addCustomer(t, d, a, "9876545001")
	var logs lockedBuffer
	store := archive.NewMemory()
	s := newShipper(t, d, corrupting{store})
	s.Log = slog.New(slog.NewTextHandler(&logs, nil))
	waitHorizon(t, d)
	if _, err := s.Ship(ctx); !errors.Is(err, changelog.ErrVerify) {
		t.Fatalf("ship with a corrupting store: %v", err)
	}
	if w := watermark(t, d); w != 0 {
		t.Fatalf("watermark moved to %d", w)
	}
	if n := count(t, d, `SELECT count(*) FROM changelog.shipments`); n != 0 {
		t.Fatalf("%d unverified files recorded", n)
	}
	if !strings.Contains(logs.String(), "ALERT change log archive file") {
		t.Fatalf("no alert logged: %s", logs.String())
	}
	s.Store = store // the disk is fixed
	if res, err := s.Ship(ctx); err != nil || res.Entries != count(t, d, `SELECT count(*) FROM changelog.entries`) {
		t.Fatalf("the retry shipped %+v, %v", res, err)
	}
}

// failingPut refuses every write, as an unreachable archive would.
type failingPut struct{ archive.Store }

func (failingPut) Put(context.Context, string, []byte) error {
	return errors.New("archive unreachable")
}

// An entry whose tenant no longer exists stops the run instead of being filed under the platform folder.
func TestShipStopsOnAnEntryWithoutATenant(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	mustExec(t, d, `INSERT INTO changelog.entries (tenant_id, table_name, row_key, op, row_version, data, actor_kind,
		schema_version) VALUES (987654, 'customers', 'gone', 'insert', 1, '{}', 'unknown', 1)`)
	store := archive.NewMemory()
	s := newShipper(t, d, store)
	waitHorizon(t, d)
	if _, err := s.Ship(ctx); err == nil {
		t.Fatal("an entry of a missing tenant shipped")
	}
	if keys, _ := store.List(ctx, "changelog/platform/"); len(keys) != 0 {
		t.Fatalf("the entry was filed under platform: %v", keys)
	}
	if w := watermark(t, d); w != 0 {
		t.Fatalf("watermark moved to %d", w)
	}
}

// A shipper without a logger still runs and logs to the default logger.
func TestShipperWithoutALogger(t *testing.T) {
	d := testutil.NewDB(t)
	a := newTenant(t, d, "Shop A")
	addCustomer(t, d, a, "9876547001")
	s := newShipper(t, d, failingPut{archive.NewMemory()})
	s.Log = nil
	s.LagAlert = time.Nanosecond
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	s.Run(ctx, time.Hour) // a nil logger would panic in the failure and lag paths
}

// When shipping falls behind the alert limit, the job says so.
func TestRunAlertsWhenShippingIsBehind(t *testing.T) {
	d := testutil.NewDB(t)
	a := newTenant(t, d, "Shop A")
	addCustomer(t, d, a, "9876546001")
	var logs lockedBuffer
	s := newShipper(t, d, failingPut{archive.NewMemory()})
	s.Log = slog.New(slog.NewTextHandler(&logs, nil))
	s.LagAlert = time.Nanosecond
	waitHorizon(t, d) // so the first run has the entry to try, and fails on the store
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { s.Run(ctx, time.Hour); close(done) }()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(logs.String(), "ALERT change log shipping is behind") {
		if time.Now().After(deadline) {
			cancel()
			t.Fatalf("no lag alert: %s", logs.String())
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done
	if !strings.Contains(logs.String(), "change log shipping failed") {
		t.Fatalf("the failed run was not logged: %s", logs.String())
	}
}

// The API role can call the shipping functions but cannot read or change the shipping tables themselves.
func TestShippingTablesAreClosedToTheApp(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	for _, sql := range []string{
		`SELECT count(*) FROM changelog.shipments`,
		`SELECT count(*) FROM changelog.tenant_keys`,
		`SELECT count(*) FROM changelog.watermark`,
		`UPDATE changelog.watermark SET txid = '999999'`,
		`DELETE FROM changelog.shipments`,
	} {
		err := d.App.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, sql)
			return err
		})
		if err == nil || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("app role ran %q: %v", sql, err)
		}
	}
	// A record call that does not start at the current watermark is refused and changes nothing.
	err := d.App.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `SELECT changelog.record_shipments(5, 10, '[]')`)
		return err
	})
	if err == nil || !strings.Contains(err.Error(), "another shipper ran") {
		t.Fatalf("a stale record call: %v", err)
	}
	if w := watermark(t, d); w != 0 {
		t.Fatalf("watermark moved to %d", w)
	}
}

// Object keys sort by transaction range inside a tenant's month folder, and are valid archive keys.
func TestObjectKeyShape(t *testing.T) {
	k := changelog.ObjectKey("0b6f1c9e-1d2a-4f3b-9c8d-7e6f5a4b3c2d", time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC), 42, 1337)
	want := "changelog/0b6f1c9e-1d2a-4f3b-9c8d-7e6f5a4b3c2d/2026/12/00000000000000000042-00000000000000001337.jsonl.zst.enc"
	if k != want {
		t.Fatalf("key %s, want %s", k, want)
	}
	if err := archive.ValidKey(k); err != nil {
		t.Fatal(err)
	}
	if err := archive.ValidKey(changelog.ObjectKey("platform", time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), 1, 1)); err != nil {
		t.Fatal(err)
	}
}
