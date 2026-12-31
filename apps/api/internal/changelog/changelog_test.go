package changelog_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

type entry struct {
	Table, Key, Op string
	Version        int64
	Data           map[string]any
	ActorKind      string
	ActorRef       *string
	RequestID      *string
	TenantID       int64
}

// entries reads the log as the owner (no row-level security), in the order it was written.
func entries(t *testing.T, d *testutil.DB, table string) []entry {
	t.Helper()
	rows, err := d.Admin.Query(context.Background(), `SELECT table_name, row_key, op, row_version, data, actor_kind,
		actor_ref, request_id, tenant_id FROM changelog.entries WHERE table_name = $1 ORDER BY id`, table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []entry
	for rows.Next() {
		var e entry
		var data []byte
		if err := rows.Scan(&e.Table, &e.Key, &e.Op, &e.Version, &data, &e.ActorKind, &e.ActorRef, &e.RequestID,
			&e.TenantID); err != nil {
			t.Fatal(err)
		}
		if data != nil {
			if err := json.Unmarshal(data, &e.Data); err != nil {
				t.Fatal(err)
			}
		}
		out = append(out, e)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func newTenant(t testing.TB, d *testutil.DB, name string) int64 {
	t.Helper()
	var id int64
	if err := d.Admin.QueryRow(context.Background(), `INSERT INTO tenants (name) VALUES ($1) RETURNING id`, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// A row's history is complete, strictly ordered, and never holds a dropped column. A change of a dropped column
// alone is not an entry.
func TestRowHistoryIsOrderedAndMasked(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	tid := newTenant(t, d, "Shop A")

	var uuid string
	if err := d.Admin.QueryRow(ctx, `INSERT INTO staff_users (tenant_id, email, role, password_hash)
		VALUES ($1, 'owner@a.test', 'owner', 'hash-one') RETURNING uuid`, tid).Scan(&uuid); err != nil {
		t.Fatal(err)
	}
	mustExec(t, d, `UPDATE staff_users SET password_hash = 'hash-two' WHERE uuid = $1`, uuid)
	mustExec(t, d, `UPDATE staff_users SET active = false WHERE uuid = $1`, uuid)
	mustExec(t, d, `DELETE FROM staff_users WHERE uuid = $1`, uuid)

	got := entries(t, d, "staff_users")
	if len(got) != 3 {
		t.Fatalf("want 3 entries (insert, update, delete), got %d: %+v", len(got), got)
	}
	wantOps := []string{"insert", "update", "delete"}
	for i, e := range got {
		if e.Op != wantOps[i] || e.Version != int64(i+1) || e.Key != uuid || e.TenantID != tid {
			t.Errorf("entry %d = %+v, want op %s version %d key %s", i, e, wantOps[i], i+1, uuid)
		}
		if _, leaked := e.Data["password_hash"]; leaked {
			t.Errorf("entry %d holds password_hash", i)
		}
	}
	if got[1].Data["active"] != false {
		t.Errorf("update entry should carry the new value, got %v", got[1].Data["active"])
	}
	if got[2].Data != nil {
		t.Errorf("a delete is a tombstone with no data, got %v", got[2].Data)
	}
}

// A platform user has no tenant. Its history is kept under tenant 0, which no tenant can read.
func TestPlatformStaffIsLoggedUnderTenantZero(t *testing.T) {
	d := testutil.NewDB(t)
	mustExec(t, d, `INSERT INTO staff_users (email, platform_role, password_hash) VALUES ('ops@platform.test', 'support', 'h')`)
	got := entries(t, d, "staff_users")
	if len(got) != 1 || got[0].TenantID != 0 || got[0].Op != "insert" {
		t.Fatalf("platform staff entries = %+v", got)
	}
}

// OTP hashes of counter credits and withdrawals never reach the log.
func TestOTPHashesAreDropped(t *testing.T) {
	d := testutil.NewDB(t)
	var cols []string
	rows, err := d.Admin.Query(context.Background(),
		`SELECT table_name, dropped_columns FROM changelog.tracked_tables ORDER BY table_name`)
	if err != nil {
		t.Fatal(err)
	}
	dropped := map[string][]string{}
	for rows.Next() {
		var tbl string
		if err := rows.Scan(&tbl, &cols); err != nil {
			t.Fatal(err)
		}
		dropped[tbl] = cols
	}
	rows.Close()
	for tbl, col := range map[string]string{
		"staff_users": "password_hash", "counter_credit_requests": "otp_hash", "withdrawal_requests": "otp_hash",
	} {
		if !contains(dropped[tbl], col) {
			t.Errorf("%s must drop %s from the log, drops %v", tbl, col, dropped[tbl])
		}
	}
	for _, col := range []string{"key_id", "wrapped_dek", "ciphertext"} {
		if !contains(dropped["provider_configs"], col) {
			t.Errorf("provider_configs must drop %s from the log, drops %v", col, dropped["provider_configs"])
		}
	}
}

// Writes through the pool carry the actor and the request id from the context; writes without one say unknown.
func TestActorAndRequestID(t *testing.T) {
	d := testutil.NewDB(t)
	tid := newTenant(t, d, "Shop A")
	ctx := db.WithTenantID(context.Background(), tid)

	insert := func(ctx context.Context, phone string) {
		t.Helper()
		err := d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, `INSERT INTO customers (tenant_id, phone) VALUES ($1, $2)`, tid, phone)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	insert(db.WithRequestID(db.WithActor(ctx, db.Actor{Kind: db.ActorStaff, Ref: "staff-uuid"}), "req-1"), "9000000001")
	insert(ctx, "9000000002")
	insert(db.WithActor(ctx, db.Actor{Kind: db.ActorSystem, Ref: "sip.scheduler"}), "9000000003")

	got := entries(t, d, "customers")
	if len(got) != 3 {
		t.Fatalf("want 3 entries, got %d", len(got))
	}
	if got[0].ActorKind != "staff" || deref(got[0].ActorRef) != "staff-uuid" || deref(got[0].RequestID) != "req-1" {
		t.Errorf("first entry actor = %s %s %s", got[0].ActorKind, deref(got[0].ActorRef), deref(got[0].RequestID))
	}
	if got[1].ActorKind != "unknown" || got[1].ActorRef != nil || got[1].RequestID != nil {
		t.Errorf("a write without an actor must say unknown, got %+v", got[1])
	}
	if got[2].ActorKind != "system" || deref(got[2].ActorRef) != "sip.scheduler" || got[2].RequestID != nil {
		t.Errorf("system entry = %+v", got[2])
	}
}

// A write that rolls back leaves no entry and no version.
func TestRollbackLeavesNothing(t *testing.T) {
	d := testutil.NewDB(t)
	tid := newTenant(t, d, "Shop A")
	ctx := db.WithTenantID(context.Background(), tid)
	boom := fmt.Errorf("boom")
	err := d.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO customers (tenant_id, phone) VALUES ($1, '9000000001')`, tid); err != nil {
			return err
		}
		return boom
	})
	if err != boom {
		t.Fatalf("want boom, got %v", err)
	}
	if got := entries(t, d, "customers"); len(got) != 0 {
		t.Fatalf("rolled back write left %d entries", len(got))
	}
	var n int
	if err := d.Admin.QueryRow(context.Background(), `SELECT count(*) FROM changelog.row_versions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 { // the tenant row itself
		t.Fatalf("row_versions has %d rows, want 1 (the tenant)", n)
	}
}

// The API role sees only its own tenant's entries and cannot write, change or remove any.
func TestTenantIsolationAndAppendOnly(t *testing.T) {
	d := testutil.NewDB(t)
	a := newTenant(t, d, "Shop A")
	b := newTenant(t, d, "Shop B")
	mustExec(t, d, `INSERT INTO customers (tenant_id, phone) VALUES ($1, '9000000001')`, a)
	mustExec(t, d, `INSERT INTO customers (tenant_id, phone) VALUES ($1, '9000000002')`, b)

	err := d.App.WithTenantTx(db.WithTenantID(context.Background(), a), func(ctx context.Context, tx pgx.Tx) error {
		var other, own int
		if err := tx.QueryRow(ctx, `SELECT count(*) FILTER (WHERE tenant_id <> $1), count(*) FILTER (WHERE tenant_id = $1)
			FROM changelog.entries`, a).Scan(&other, &own); err != nil {
			return err
		}
		if other != 0 {
			t.Errorf("tenant A sees %d entries of other tenants", other)
		}
		if own != 2 { // its tenant row and its customer
			t.Errorf("tenant A sees %d of its own entries, want 2", own)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	for _, stmt := range []string{
		`INSERT INTO changelog.entries (tenant_id, table_name, row_key, op, row_version, data, actor_kind, schema_version)
		 VALUES (1, 'customers', 'x', 'insert', 99, '{}', 'system', 1)`,
		`UPDATE changelog.entries SET data = '{}' WHERE op = 'insert'`,
		`DELETE FROM changelog.entries`,
		`TRUNCATE changelog.entries`,
		`UPDATE changelog.row_versions SET version = 1`,
		`SELECT changelog.track('audit_logs', 'id', 'tenant_id', '{}', 1)`,
	} {
		err := d.App.WithTenantTx(db.WithTenantID(context.Background(), a), func(ctx context.Context, tx pgx.Tx) error {
			_, err := tx.Exec(ctx, stmt)
			return err
		})
		if err == nil {
			t.Errorf("the API role ran %q", stmt)
		}
	}
}

// Concurrent writes to one row get consecutive versions with no gap and no repeat.
func TestConcurrentWritesGetConsecutiveVersions(t *testing.T) {
	d := testutil.NewDB(t)
	tid := newTenant(t, d, "Shop A")
	var uuid string
	if err := d.Admin.QueryRow(context.Background(),
		`INSERT INTO customers (tenant_id, phone) VALUES ($1, '9000000001') RETURNING uuid`, tid).Scan(&uuid); err != nil {
		t.Fatal(err)
	}
	const writers = 8
	var wg sync.WaitGroup
	errs := make(chan error, writers)
	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			err := d.App.WithTenantTx(db.WithTenantID(context.Background(), tid), func(ctx context.Context, tx pgx.Tx) error {
				_, err := tx.Exec(ctx, `UPDATE customers SET first_name = $1 WHERE uuid = $2`, fmt.Sprintf("n%d", i), uuid)
				return err
			})
			errs <- err
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got := entries(t, d, "customers")
	var versions []int64
	for _, e := range got {
		versions = append(versions, e.Version)
	}
	sort.Slice(versions, func(i, j int) bool { return versions[i] < versions[j] })
	for i, v := range versions {
		if v != int64(i+1) {
			t.Fatalf("versions %v are not 1..%d", versions, writers+1)
		}
	}
	// The newest version holds the value the table holds now.
	var last entry
	for _, e := range got {
		if e.Version == int64(writers+1) {
			last = e
		}
	}
	var now string
	if err := d.Admin.QueryRow(context.Background(), `SELECT first_name FROM customers WHERE uuid = $1`, uuid).Scan(&now); err != nil {
		t.Fatal(err)
	}
	if last.Data["first_name"] != now {
		t.Errorf("last version holds %v, table holds %s", last.Data["first_name"], now)
	}
}

// Every tenant table is either logged or listed here as not logged, so a new table cannot be left out silently.
func TestEveryTenantTableIsDecided(t *testing.T) {
	notLogged := map[string]string{
		"auth_sessions":              "sessions are high volume noise",
		"auth_rate_events":           "rate limit counters",
		"otp_challenges":             "one time codes",
		"staff_totp":                 "sealed second factor secrets, secret material stays out of the log",
		"staff_recovery_codes":       "recovery code hashes, secret material stays out of the log",
		"staff_mfa_challenges":       "short lived second step tokens",
		"staff_password_resets":      "short lived password reset requests; the password change itself is logged",
		"events":                     "the outbox has its own retention",
		"notifications":              "delivery state; the business write is logged",
		"audit_logs":                 "audit rows are themselves the record",
		"counter_credit_otps":        "retired by 0005, replaced by counter_credit_requests",
		"fraud_decisions":            "append-only decision record of the fraud checks, a log of its own (the flags and limits are logged)",
		"reconciliation_runs":        "no code writes it yet; decide when reconciliation lands",
		"support_ticket_transitions": "append-only history of status changes, the log itself; the ticket is logged (support_tickets)",
		"api_key_usage":              "last use time of a key, written on use; the key itself is logged (api_keys)",
		"webhook_deliveries":         "the delivery log is a log of its own, with one row per try in webhook_delivery_attempts",
		"webhook_delivery_attempts":  "one row per try of a delivery, the log itself",
		"invoice_counters":           "serial counter of the document numbers; every number it hands out is on an invoice, which is logged",
		"statement_lines":            "the ledger rows copied into a statement; the statement itself is logged and the ledger is the record",
		"vendor_audit":               "vendor platform, separate service",
		"vendor_clients":             "vendor platform, separate service",
		"vendor_orders":              "vendor platform, separate service",
		"vendor_purchases":           "vendor platform, separate service",
		"vendor_settlement_lines":    "vendor platform, separate service",
		"vendor_settlements":         "vendor platform, separate service",
	}
	d := testutil.NewDB(t)
	rows, err := d.Admin.Query(context.Background(), `
		SELECT c.relname, t.table_name IS NOT NULL,
		       EXISTS (SELECT 1 FROM pg_trigger g WHERE g.tgrelid = c.oid AND g.tgname = 'changelog_capture')
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace AND n.nspname = 'public'
		LEFT JOIN changelog.tracked_tables t ON t.table_name = c.relname
		WHERE c.relkind IN ('r', 'p')
		  AND (EXISTS (SELECT 1 FROM pg_attribute a WHERE a.attrelid = c.oid AND a.attname = 'tenant_id' AND NOT a.attisdropped)
		       OR c.relname = 'tenants')`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		var tracked, trigger bool
		if err := rows.Scan(&name, &tracked, &trigger); err != nil {
			t.Fatal(err)
		}
		_, skipped := notLogged[name]
		switch {
		case tracked && !trigger:
			t.Errorf("%s is in changelog.tracked_tables but has no capture trigger", name)
		case !tracked && trigger:
			t.Errorf("%s has a capture trigger but is not in changelog.tracked_tables", name)
		case tracked && skipped:
			t.Errorf("%s is logged and also listed as not logged", name)
		case !tracked && !skipped:
			t.Errorf("tenant table %s is neither logged (changelog.track in a migration) nor listed as not logged here", name)
		}
	}
}

// A logged table must not carry a column that looks like a secret unless the capture drops it, so a new
// credential column cannot reach the log by accident.
func TestLoggedTablesHoldNoUndroppedSecrets(t *testing.T) {
	d := testutil.NewDB(t)
	rows, err := d.Admin.Query(context.Background(), `
		SELECT t.table_name, a.attname
		FROM changelog.tracked_tables t
		JOIN pg_class c ON c.relname = t.table_name AND c.relnamespace = 'public'::regnamespace
		JOIN pg_attribute a ON a.attrelid = c.oid AND a.attnum > 0 AND NOT a.attisdropped
		WHERE a.attname ~* '(password|passwd|secret|token|credential|api_key|private_key|ciphertext|wrapped_dek|^otp(_hash|_code)?$|_otp(_hash|_code)?$)'
		  AND NOT (a.attname = ANY (t.dropped_columns))`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var table, col string
		if err := rows.Scan(&table, &col); err != nil {
			t.Fatal(err)
		}
		t.Errorf("%s.%s looks like a secret and is not dropped from the change log", table, col)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

// The partition job finds nothing to do right after the migration, keeps three months ahead, and reports no
// stray entries.
func TestPartitionsAhead(t *testing.T) {
	d := testutil.NewDB(t)
	p := &changelog.Partitions{DB: d.App, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	n, err := p.Ensure(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if n != 0 {
		t.Errorf("migration should already have made the partitions, job made %d", n)
	}
	now := time.Now().UTC()
	for i := 0; i <= changelog.MonthsAhead; i++ {
		m := time.Date(now.Year(), now.Month()+time.Month(i), 1, 0, 0, 0, 0, time.UTC)
		name := fmt.Sprintf("changelog.entries_%04d_%02d", m.Year(), int(m.Month()))
		var ok bool
		if err := d.Admin.QueryRow(context.Background(), `SELECT to_regclass($1) IS NOT NULL`, name).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		if !ok {
			t.Errorf("partition %s is missing", name)
		}
	}
	p.MonthsAhead = changelog.MonthsAhead + 2
	if n, err = p.Ensure(context.Background()); err != nil || n != 2 {
		t.Errorf("asking for two more months made %d partitions, err %v", n, err)
	}
}

// BenchmarkCaptureCost measures what the trigger adds to a write, on the busiest money table shape. Run with
// TEST_DATABASE_URL set: go test ./internal/changelog/ -run '^$' -bench CaptureCost
func BenchmarkCaptureCost(b *testing.B) {
	d := testutil.NewDB(b)
	ctx := context.Background()
	tid := newTenant(b, d, "Bench")
	seq := 0
	for _, logged := range []bool{false, true} {
		name := "without_log"
		if logged {
			name = "with_log"
		}
		b.Run(name, func(b *testing.B) {
			state := "DISABLE"
			if logged {
				state = "ENABLE"
			}
			if _, err := d.Admin.Exec(ctx, `ALTER TABLE customers `+state+` TRIGGER changelog_capture`); err != nil {
				b.Fatal(err)
			}
			tctx := db.WithTenantID(ctx, tid)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				seq++
				phone := fmt.Sprintf("%010d", seq)
				err := d.App.WithTenantTx(tctx, func(ctx context.Context, tx pgx.Tx) error {
					_, err := tx.Exec(ctx, `INSERT INTO customers (tenant_id, phone) VALUES ($1, $2)`, tid, phone)
					return err
				})
				if err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}

func mustExec(t *testing.T, d *testutil.DB, sql string, args ...any) {
	t.Helper()
	if _, err := d.Admin.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
