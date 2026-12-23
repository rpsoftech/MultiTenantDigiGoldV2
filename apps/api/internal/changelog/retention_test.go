package changelog_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/s3test"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// monthsAgo is the first day of the UTC month n months before this one.
func monthsAgo(n int) time.Time {
	now := time.Now().UTC()
	return time.Date(now.Year(), now.Month()-time.Month(n), 1, 0, 0, 0, 0, time.UTC)
}

func partition(m time.Time) string { return "entries_" + m.Format("2006_01") }

// age gives a month its partition and moves every entry still in a later month into it.
func age(t *testing.T, d *testutil.DB, months int) {
	t.Helper()
	from, to := monthsAgo(months), monthsAgo(months-1)
	mustExec(t, d, `CREATE TABLE IF NOT EXISTS changelog.`+partition(from)+` PARTITION OF changelog.entries
		FOR VALUES FROM ('`+from.Format(time.RFC3339)+`') TO ('`+to.Format(time.RFC3339)+`')`)
	mustExec(t, d, `UPDATE changelog.entries SET created_at = $1 WHERE created_at >= date_trunc('month', now(), 'UTC')`,
		from.Add(48*time.Hour))
}

func hasPartition(t *testing.T, d *testutil.DB, months int) bool {
	t.Helper()
	return count(t, d, `SELECT count(*) FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE n.nspname = 'changelog' AND c.relname = $1`, partition(monthsAgo(months))) == 1
}

func shipAll(t *testing.T, d *testutil.DB, s *changelog.Shipper) {
	t.Helper()
	waitHorizon(t, d)
	if _, err := s.Ship(context.Background()); err != nil {
		t.Fatal(err)
	}
	if n := count(t, d, `SELECT count(*) FROM changelog.entries e, changelog.watermark w WHERE e.txid > w.txid`); n != 0 {
		t.Fatalf("%d entries not shipped", n)
	}
}

// oldMonth returns a shipper that keeps two months, with two tenants' entries shipped from three months ago.
func oldMonth(t *testing.T) (*testutil.DB, *archive.Memory, *changelog.Shipper) {
	t.Helper()
	d := testutil.NewDB(t)
	a := d.SeedTenant(t, "Shop A", "a.example.test", "active").ID
	b := d.SeedTenant(t, "Shop B", "b.example.test", "active").ID
	addCustomer(t, d, a, "9000000001")
	addCustomer(t, d, b, "9000000002")
	age(t, d, 3)
	store := archive.NewMemory()
	s := newShipper(t, d, store)
	s.HotMonths = 2
	shipAll(t, d, s)
	return d, store, s
}

func keptWith(t *testing.T, d *testutil.DB, s *changelog.Shipper, reason string) {
	t.Helper()
	dropped, err := s.DropShipped(context.Background())
	if err == nil || !strings.Contains(err.Error(), reason) || len(dropped) != 0 {
		t.Fatalf("dropped %v, err %v; want the month kept: %s", dropped, err, reason)
	}
	if !hasPartition(t, d, 3) || count(t, d, `SELECT count(*) FROM changelog.`+partition(monthsAgo(3))) == 0 {
		t.Fatal("the month is gone")
	}
}

func TestDropShippedRemovesOnlyOldShippedMonths(t *testing.T) {
	d, store, s := oldMonth(t)
	a := int64(count(t, d, `SELECT min(tenant_id)::int FROM changelog.entries WHERE tenant_id > 0`))
	// The oldest month that must stay, shipped like the old one.
	addCustomer(t, d, a, "9000000003")
	age(t, d, 2)
	shipAll(t, d, s)
	files, _ := store.List(context.Background(), "")
	old := count(t, d, `SELECT count(*) FROM changelog.`+partition(monthsAgo(3)))

	dropped, err := s.DropShipped(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(dropped) != 1 || !dropped[0].Month.Equal(monthsAgo(3)) || dropped[0].Entries != int64(old) || old == 0 {
		t.Fatalf("dropped = %+v, the month held %d", dropped, old)
	}
	if hasPartition(t, d, 3) || !hasPartition(t, d, 2) || !hasPartition(t, d, 0) {
		t.Fatal("only the month before the two kept ones may go")
	}
	if after, _ := store.List(context.Background(), ""); len(after) != len(files) {
		t.Fatalf("archive files %d, before %d: dropping must not touch the archive", len(after), len(files))
	}
}

func TestDropShippedKeepsEverythingByDefault(t *testing.T) {
	d, _, s := oldMonth(t)
	s.HotMonths = 0
	if dropped, err := s.DropShipped(context.Background()); err != nil || len(dropped) != 0 || !hasPartition(t, d, 3) {
		t.Fatal(dropped, err)
	}
}

func TestDropShippedKeepsAMonthWithUnshippedEntries(t *testing.T) {
	d := testutil.NewDB(t)
	a := d.SeedTenant(t, "Shop A", "a.example.test", "active").ID
	addCustomer(t, d, a, "9000000001")
	age(t, d, 3)
	s := newShipper(t, d, archive.NewMemory())
	s.HotMonths = 2
	keptWith(t, d, s, "not shipped yet")
}

func TestDropShippedKeepsAMonthItCannotProve(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		damage func(t *testing.T, d *testutil.DB, store *archive.Memory, object string)
		reason string
	}{
		"a file is gone": {func(t *testing.T, _ *testutil.DB, store *archive.Memory, object string) {
			if err := store.Delete(ctx, object); err != nil {
				t.Fatal(err)
			}
		}, "object not found"},
		"a file changed": {func(t *testing.T, _ *testutil.DB, store *archive.Memory, object string) {
			b, err := store.Get(ctx, object)
			if err != nil {
				t.Fatal(err)
			}
			b[len(b)-1] ^= 1
			if err := store.Put(ctx, object, b); err != nil {
				t.Fatal(err)
			}
		}, "checksum differs"},
		"a tenant key is gone": {func(t *testing.T, d *testutil.DB, _ *archive.Memory, _ string) {
			mustExec(t, d, `DELETE FROM changelog.tenant_keys`)
		}, "archive key"},
		"a file is no longer recorded": {func(t *testing.T, d *testutil.DB, _ *archive.Memory, object string) {
			mustExec(t, d, `DELETE FROM changelog.shipments WHERE object_key = $1`, object)
		}, "does not match its archive files"},
		"an entry is in no file": {func(t *testing.T, d *testutil.DB, _ *archive.Memory, _ string) {
			mustExec(t, d, `INSERT INTO changelog.entries (tenant_id, table_name, row_key, op, row_version, actor_kind,
				txid, schema_version, created_at)
				SELECT tenant_id, table_name, row_key, 'delete', row_version + 1, 'system', txid, 1, created_at
				FROM changelog.entries WHERE tenant_id > 0 LIMIT 1`)
		}, "does not match its archive files"},
	} {
		t.Run(name, func(t *testing.T) {
			d, store, s := oldMonth(t)
			keys, err := store.List(ctx, "changelog/")
			if err != nil || len(keys) == 0 {
				t.Fatal(keys, err)
			}
			tc.damage(t, d, store, keys[0])
			s2 := newShipper(t, d, store) // no cached tenant keys
			s2.HotMonths = s.HotMonths
			keptWith(t, d, s2, tc.reason)
		})
	}
}

// The database itself refuses, whatever the job passes: files not named as checked, a month still kept, no kept month.
func TestDropMonthChecksInTheDatabase(t *testing.T) {
	d, _, _ := oldMonth(t)
	ctx := context.Background()
	for name, tc := range map[string]struct {
		month    time.Time
		keep     int
		verified string
		want     string
	}{
		"unverified files": {monthsAgo(3), 2, `'{}'::bigint[]`, "were not verified"},
		"null list":        {monthsAgo(3), 2, `NULL::bigint[]`, "were not verified"},
		"month still kept": {monthsAgo(0), 2, `(SELECT array_agg(id) FROM changelog.shipments)`, "not old enough"},
		"keeps nothing":    {monthsAgo(3), 0, `(SELECT array_agg(id) FROM changelog.shipments)`, "at least one month"},
	} {
		_, err := d.Admin.Exec(ctx, `SELECT changelog.drop_month($1, $2, `+tc.verified+`)`, tc.month, tc.keep)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
	if !hasPartition(t, d, 3) || !hasPartition(t, d, 0) {
		t.Fatal("a partition is gone")
	}
	for _, sql := range []string{`DROP TABLE changelog.` + partition(monthsAgo(3)), `DELETE FROM changelog.entries`} {
		if _, err := d.App.Raw().Exec(ctx, sql); err == nil {
			t.Errorf("the api role could run %s", sql)
		}
	}
}

// The running job drops the old month by itself, to and from a bucket of an S3 compatible store.
func TestRunShipsToABucketAndDrops(t *testing.T) {
	opts, _ := s3test.Bucket(t)
	bucket, err := archive.NewS3(opts)
	if err != nil {
		t.Fatal(err)
	}
	d := testutil.NewDB(t)
	a := d.SeedTenant(t, "Shop A", "a.example.test", "active")
	addCustomer(t, d, a.ID, "9000000001")
	age(t, d, 3)
	s := newShipper(t, d, bucket)
	s.HotMonths = 1
	waitHorizon(t, d)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); s.Run(ctx, 50*time.Millisecond) }()
	defer func() { cancel(); <-done }()
	for deadline := time.Now().Add(60 * time.Second); hasPartition(t, d, 3); time.Sleep(50 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the old month was not dropped")
		}
	}
	keys, err := bucket.List(context.Background(), "changelog/"+a.UUID+"/")
	if err != nil || len(keys) == 0 {
		t.Fatal(keys, err)
	}
}
