package backup

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
)

func testKeys(t *testing.T, id string) *secretbox.Keyring {
	t.Helper()
	k, err := secretbox.NewKeyring(map[string][]byte{id: bytes.Repeat([]byte(id[:1]), 32)}, id)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time                  { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Add(d time.Duration)             { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }
func newClock(t time.Time) *clock                { return &clock{t: t} }
func at(y int, m time.Month, d, h int) time.Time { return time.Date(y, m, d, h, 5, 0, 0, time.UTC) }

func newService(t *testing.T, now time.Time) (*Service, *archive.Memory, *FakeDumper, *clock) {
	t.Helper()
	st, dump, clk := archive.NewMemory(), &FakeDumper{Data: []byte("PGDMP-fake-database-dump")}, newClock(now)
	return &Service{Dumper: dump, Restorer: &FakeRestorer{}, Store: st, Keys: testKeys(t, "a1"), Now: clk.Now}, st, dump, clk
}

func TestSealOpenRoundTripAndBinding(t *testing.T) {
	keys := testKeys(t, "a1")
	aad := ObjectAAD("backup", "platform", "backups/hourly/2026/12/21/10.dump.enc")
	blob, err := SealBlob(keys, aad, []byte("secret dump"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(blob, []byte("secret dump")) {
		t.Fatal("plain text found in the sealed object")
	}
	got, err := OpenBlob(keys, aad, blob)
	if err != nil || string(got) != "secret dump" {
		t.Fatalf("open: %q %v", got, err)
	}
	// Another name, another owner, another key and a flipped byte must all fail to open.
	if _, err := OpenBlob(keys, ObjectAAD("backup", "platform", "backups/hourly/2026/12/21/11.dump.enc"), blob); !errors.Is(err, secretbox.ErrOpen) {
		t.Fatalf("other key name opened: %v", err)
	}
	if _, err := OpenBlob(keys, ObjectAAD("export", "platform", "backups/hourly/2026/12/21/10.dump.enc"), blob); !errors.Is(err, secretbox.ErrOpen) {
		t.Fatalf("other kind opened: %v", err)
	}
	if _, err := OpenBlob(testKeys(t, "b1"), aad, blob); err == nil {
		t.Fatal("opened with the wrong master key")
	}
	bad := bytes.Clone(blob)
	bad[len(bad)-1] ^= 1
	if _, err := OpenBlob(keys, aad, bad); !errors.Is(err, secretbox.ErrOpen) {
		t.Fatalf("damaged object opened: %v", err)
	}
	if _, err := OpenBlob(keys, aad, []byte("junk")); !errors.Is(err, ErrBadBlob) {
		t.Fatalf("junk: %v", err)
	}
}

func TestRunWritesThreeTiersOnceAndIsIdempotent(t *testing.T) {
	s, st, dump, _ := newService(t, at(2026, 12, 21, 10))
	res, err := s.Run(context.Background())
	if err != nil || !res.Dumped || len(res.Written) != 3 {
		t.Fatalf("first run: %+v %v", res, err)
	}
	for _, k := range []string{"backups/hourly/2026/12/21/10.dump.enc", "backups/monthly/2026/12.dump.enc", "backups/yearly/2026.dump.enc"} {
		blob, err := st.Get(context.Background(), k)
		if err != nil {
			t.Fatalf("missing %s", k)
		}
		if bytes.Contains(blob, []byte("PGDMP")) {
			t.Fatalf("%s holds plain text", k)
		}
		plain, err := OpenBlob(s.Keys, ObjectAAD("backup", "platform", k), blob)
		if err != nil || string(plain) != string(dump.Data) {
			t.Fatalf("%s does not open to the dump: %v", k, err)
		}
	}
	// Same hour again: nothing new, no second dump.
	if res, err = s.Run(context.Background()); err != nil || res.Dumped || len(res.Written) != 0 || dump.Calls != 1 {
		t.Fatalf("second run: %+v %v calls=%d", res, err, dump.Calls)
	}
	// Next hour: only the hourly tier is new.
	s.Now = newClock(at(2026, 12, 21, 11)).Now
	if res, err = s.Run(context.Background()); err != nil || len(res.Written) != 1 || !strings.Contains(res.Written[0], "hourly") {
		t.Fatalf("next hour: %+v %v", res, err)
	}
	// Next month: hourly and monthly.
	s.Now = newClock(at(2027, 1, 1, 0)).Now
	if res, _ = s.Run(context.Background()); len(res.Written) != 3 {
		t.Fatalf("new year: %+v", res)
	}
}

func TestRetentionKeepsNewestAndNeverYearly(t *testing.T) {
	s, st, _, clk := newService(t, at(2026, 1, 1, 0))
	s.KeepHourly, s.KeepMonthly = 3, 2
	ctx := context.Background()
	for i := 0; i < 6; i++ {
		if _, err := s.Run(ctx); err != nil {
			t.Fatal(err)
		}
		clk.Add(time.Hour)
	}
	hourly, _ := st.List(ctx, "backups/hourly/")
	if len(hourly) != 3 || !strings.HasSuffix(hourly[2], "05.dump.enc") || !strings.HasSuffix(hourly[0], "03.dump.enc") {
		t.Fatalf("hourly kept: %v", hourly)
	}
	for m := 1; m <= 5; m++ {
		clk.t = at(2026, time.Month(m), 1, 0)
		if _, err := s.Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	monthly, _ := st.List(ctx, "backups/monthly/")
	if len(monthly) != 2 || monthly[0] != "backups/monthly/2026/04.dump.enc" {
		t.Fatalf("monthly kept: %v", monthly)
	}
	for y := 2027; y <= 2030; y++ {
		clk.t = at(y, 6, 1, 0)
		if _, err := s.Run(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if yearly, _ := st.List(ctx, "backups/yearly/"); len(yearly) != 5 {
		t.Fatalf("yearly must all stay: %v", yearly)
	}
}

type failStore struct {
	archive.Store
	failPut, failDelete bool
	deletes             int
}

func (f *failStore) Put(ctx context.Context, k string, b []byte) error {
	if f.failPut {
		return errors.New("disk full")
	}
	return f.Store.Put(ctx, k, b)
}

func (f *failStore) Delete(ctx context.Context, k string) error {
	f.deletes++
	return f.Store.Delete(ctx, k)
}

func TestFailedWriteNeverPrunesOldBackups(t *testing.T) {
	s, st, _, clk := newService(t, at(2026, 12, 21, 0))
	ctx := context.Background()
	for i := 0; i < 3; i++ {
		if _, err := s.Run(ctx); err != nil {
			t.Fatal(err)
		}
		clk.Add(time.Hour)
	}
	// Retention is tightened now, so a run that pruned despite its failed write would remove two of the three.
	s.KeepHourly = 1
	fs := &failStore{Store: st, failPut: true}
	s.Store = fs
	if _, err := s.Run(ctx); err == nil {
		t.Fatal("a failed write must be an error")
	}
	if fs.deletes != 0 {
		t.Fatal("retention ran after a failed write")
	}
	if keys, _ := st.List(ctx, "backups/hourly/"); len(keys) != 3 {
		t.Fatalf("every backup must stay after a failed write: %v", keys)
	}
}

func TestDumpFailureWritesNothing(t *testing.T) {
	s, st, dump, _ := newService(t, at(2026, 12, 21, 10))
	dump.Err = errors.New("pg_dump exploded")
	if _, err := s.Run(context.Background()); err == nil {
		t.Fatal("want an error")
	}
	if keys, _ := st.List(context.Background(), "backups/"); len(keys) != 0 {
		t.Fatalf("objects written after a failed dump: %v", keys)
	}
}

func TestRestoreTestOpensTheStoredBackupAndRunsOncePerDay(t *testing.T) {
	s, st, dump, clk := newService(t, at(2026, 12, 21, 10))
	rs := &FakeRestorer{Want: dump.Data}
	s.Restorer = rs
	ctx := context.Background()
	if _, _, err := s.VerifyLatest(ctx); !errors.Is(err, ErrNoBackup) {
		t.Fatalf("no backup yet: %v", err)
	}
	if _, err := s.Run(ctx); err != nil {
		t.Fatal(err)
	}
	v, ran, err := s.VerifyLatest(ctx)
	if err != nil || !ran || v.Key != "backups/hourly/2026/12/21/10.dump.enc" || v.SizeBytes != len(dump.Data) || v.SHA256 != sum(dump.Data) {
		t.Fatalf("verify: %+v %v %v", v, ran, err)
	}
	if _, ran, err = s.VerifyLatest(ctx); err != nil || ran || rs.Calls != 1 {
		t.Fatalf("second verify the same day: ran=%v err=%v calls=%d", ran, err, rs.Calls)
	}
	clk.Add(24 * time.Hour)
	if _, ran, _ = s.VerifyLatest(ctx); !ran || rs.Calls != 2 {
		t.Fatalf("next day must verify again: ran=%v calls=%d", ran, rs.Calls)
	}
	// A corrupted object fails the test, loudly, and leaves no marker so the next tick tries again.
	clk.Add(24 * time.Hour)
	key := "backups/hourly/2026/12/21/10.dump.enc"
	blob, _ := st.Get(ctx, key)
	blob[len(blob)-1] ^= 1
	_ = st.Put(ctx, key, blob)
	if _, ran, err = s.VerifyLatest(ctx); err == nil || ran {
		t.Fatalf("a damaged backup must fail the restore test: ran=%v err=%v", ran, err)
	}
	if _, err := st.Get(ctx, "backups/verified/2026-12-23.json.enc"); !errors.Is(err, archive.ErrNotFound) {
		t.Fatal("a failed check left a marker")
	}
	// A restorer that cannot restore fails the test too.
	_ = st.Put(ctx, key, append(blob[:len(blob)-1:len(blob)-1], blob[len(blob)-1]^1))
	rs.Err = errors.New("restore failed")
	if _, ran, err = s.VerifyLatest(ctx); err == nil || ran {
		t.Fatalf("restore error must surface: %v", err)
	}
}

func TestVerifyRejectsBackupSealedUnderAnotherName(t *testing.T) {
	s, st, _, _ := newService(t, at(2026, 12, 21, 10))
	ctx := context.Background()
	if _, err := s.Run(ctx); err != nil {
		t.Fatal(err)
	}
	blob, _ := st.Get(ctx, "backups/hourly/2026/12/21/10.dump.enc")
	_ = st.Put(ctx, "backups/hourly/2026/12/21/11.dump.enc", blob) // an old backup passed off as a newer one
	if _, err := s.Verify(ctx, "backups/hourly/2026/12/21/11.dump.enc"); !errors.Is(err, secretbox.ErrOpen) {
		t.Fatalf("renamed backup verified: %v", err)
	}
}

func TestTickRaisesAnAlertWhenTheDumpFails(t *testing.T) {
	var logs bytes.Buffer
	s, _, dump, _ := newService(t, at(2026, 12, 21, 10))
	s.Log = newTextLogger(&logs)
	dump.Err = errors.New("connection refused for postgres://backup:hunter2@db/app")
	_ = s.Tick(context.Background())
	if !strings.Contains(logs.String(), "ALERT backup failed") {
		t.Fatalf("no alert: %s", logs.String())
	}
}

func TestLinkTokens(t *testing.T) {
	clk := newClock(at(2026, 12, 21, 10))
	s := &Service{LinkSecret: []byte("0123456789abcdef0123456789abcdef"), Now: clk.Now}
	mk := func(secret []byte, tenant, export string, exp time.Time) string {
		x := &Service{LinkSecret: secret}
		raw := []byte(`{"t":"` + tenant + `","e":"` + export + `","x":` + itoa(exp.Unix()) + `}`)
		return b64(raw) + "." + b64(x.sign(raw))
	}
	good := mk(s.LinkSecret, "T", "E", clk.Now().Add(time.Minute))
	if p, err := s.parseLink(good); err != nil || p.Tenant != "T" || p.Export != "E" {
		t.Fatalf("good link: %+v %v", p, err)
	}
	cases := map[string]string{
		"expired":      mk(s.LinkSecret, "T", "E", clk.Now().Add(-time.Second)),
		"other secret": mk([]byte("ffffffffffffffffffffffffffffffff"), "T", "E", clk.Now().Add(time.Minute)),
		"no dot":       "abc",
		"empty":        "",
		"bad base64":   "!!!.???",
	}
	for name, tok := range cases {
		if _, err := s.parseLink(tok); !errors.Is(err, ErrBadLink) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A payload changed after signing fails.
	a, b, _ := cut(good, '.')
	forged := b64(bytes.Replace(unb64(a), []byte(`"t":"T"`), []byte(`"t":"U"`), 1)) + "." + b
	if _, err := s.parseLink(forged); !errors.Is(err, ErrBadLink) {
		t.Errorf("forged payload: %v", err)
	}
	// With no secret nothing parses, not even a link signed with the empty key.
	if _, err := (&Service{Now: clk.Now}).parseLink(mk(nil, "T", "E", clk.Now().Add(time.Minute))); !errors.Is(err, ErrBadLink) {
		t.Errorf("no secret: %v", err)
	}
}

func TestRedactHidesTheConnectionString(t *testing.T) {
	url := "postgres://backup:hunter2@db:5432/app"
	got := redact("could not connect using "+url+": refused", url)
	if strings.Contains(got, "hunter2") || !strings.Contains(got, "[url]") {
		t.Fatalf("redact: %q", got)
	}
	if lastLine("a\nb\nlast one") != "last one" {
		t.Fatal("lastLine")
	}
}

type countingStore struct {
	archive.Store
	gets int
}

func (c *countingStore) Get(ctx context.Context, k string) ([]byte, error) {
	c.gets++
	return c.Store.Get(ctx, k)
}

func TestRunChecksForObjectsWithoutReadingThem(t *testing.T) {
	s, st, _, _ := newService(t, at(2026, 12, 21, 10))
	cs := &countingStore{Store: st}
	s.Store = cs
	for i := 0; i < 3; i++ {
		if _, err := s.Run(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if cs.gets != 0 {
		t.Fatalf("Run read %d objects just to see whether they exist", cs.gets)
	}
}

func TestRestoreTestNeedsStoreAndKeys(t *testing.T) {
	ctx := context.Background()
	for name, s := range map[string]*Service{
		"no store": {Restorer: &FakeRestorer{}, Keys: testKeys(t, "a1")},
		"no keys":  {Restorer: &FakeRestorer{}, Store: archive.NewMemory()},
	} {
		if _, err := s.Verify(ctx, "backups/hourly/2026/12/21/10.dump.enc"); err == nil {
			t.Errorf("%s: Verify must refuse, not panic", name)
		}
		if _, _, err := s.VerifyLatest(ctx); err == nil {
			t.Errorf("%s: VerifyLatest must refuse, not panic", name)
		}
	}
}

func TestPgEnvKeepsTheConnectionOutOfTheCommandLine(t *testing.T) {
	env, err := pgEnv("postgres://backup:p%40ss@db.internal:6432/app?sslmode=require")
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, e := range env {
		have[e] = true
	}
	for _, want := range []string{"PGHOST=db.internal", "PGPORT=6432", "PGUSER=backup", "PGPASSWORD=p@ss", "PGDATABASE=app", "PGSSLMODE=require"} {
		if !have[want] {
			t.Errorf("missing %s", want)
		}
	}
	_, err = pgEnv("mysql://root:hunter2@db/app")
	if err == nil || strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("a bad url must fail without echoing it: %v", err)
	}
}

func TestPublicRowDropsInternalIdsAndNamesReferencesByUUID(t *testing.T) {
	row := map[string]json.RawMessage{
		"id": json.RawMessage(`7`), "uuid": json.RawMessage(`"u-7"`), "tenant_id": json.RawMessage(`1`),
		"customer_id": json.RawMessage(`42`), "created_by_staff": json.RawMessage(`9`), "gone_id": json.RawMessage(`5`),
		"entity_id": json.RawMessage(`3`), "provider_payment_id": json.RawMessage(`"pay_X"`), "paise": json.RawMessage(`1500`),
		"parent_id": json.RawMessage(`null`),
	}
	fk := map[string]string{"tenant_id": "tenants", "customer_id": "customers", "created_by_staff": "staff_users", "gone_id": "customers", "parent_id": "customers"}
	uuids := map[string]map[int64]string{"customers": {42: "c-42"}, "staff_users": {9: "s-9"}}
	got := publicRow(row, fk, uuids)
	want := map[string]string{"uuid": `"u-7"`, "customer_uuid": `"c-42"`, "created_by_staff_uuid": `"s-9"`, "provider_payment_id": `"pay_X"`, "paise": `1500`}
	if len(got) != len(want) {
		t.Fatalf("got %v", got)
	}
	for k, v := range want {
		if string(got[k]) != v {
			t.Errorf("%s = %s, want %s", k, got[k], v)
		}
	}
}

func TestPublicRowTreatsNullReferencesAsNoReference(t *testing.T) {
	row := map[string]json.RawMessage{"customer_id": json.RawMessage(`null`), "note_id": json.RawMessage(` null `), "n": json.RawMessage(`0`), "ext_id": json.RawMessage(`0`)}
	uuids := map[string]map[int64]string{"customers": {0: "must-not-be-used"}}
	got := publicRow(row, map[string]string{"customer_id": "customers"}, uuids)
	// A null foreign key must not resolve to the row with id 0, and a null *_id is not an internal id: it stays null.
	if _, ok := got["customer_uuid"]; ok {
		t.Fatalf("a null reference became %s", got["customer_uuid"])
	}
	if string(got["note_id"]) != " null " && string(got["note_id"]) != "null" {
		t.Fatalf("note_id: %q", got["note_id"])
	}
	if _, ok := got["ext_id"]; ok {
		t.Fatal("a numeric *_id must still be dropped")
	}
	if string(got["n"]) != "0" {
		t.Fatalf("n: %q", got["n"])
	}
}
