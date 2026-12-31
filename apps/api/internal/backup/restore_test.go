package backup

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// pg_dump and pg_restore of at least the server's major version. Without them the test is skipped, unless
// REQUIRE_PG_CLIENT is set.
func needPgClient(t *testing.T) {
	t.Helper()
	out, err := exec.Command("pg_dump", "--version").Output()
	m := regexp.MustCompile(`\) (\d+)`).FindSubmatch(out)
	if err == nil && m != nil {
		if major, _ := strconv.Atoi(string(m[1])); major >= 18 {
			return
		}
	}
	if os.Getenv("REQUIRE_PG_CLIENT") != "" {
		t.Fatalf("pg_dump 18 or newer is required: %q %v", out, err)
	}
	t.Skip("no pg_dump 18 or newer")
}

// The real tools on the real schema, with the roles a managed database allows: neither one is a superuser. The second
// restore goes into a scratch database that already holds the first, as on the second day of the restore test.
func TestDumpAndRepeatedRestoreAsOrdinaryRoles(t *testing.T) {
	needPgClient(t)
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "Shop", "shop.example.com", "active")
	d.SeedCustomer(t, tn.ID, "+919800000001")
	ctx := context.Background()

	suffix := strings.ReplaceAll(uuid.NewString(), "-", "")[:12]
	backupRole, scratchRole, scratchDB := "bk_"+suffix, "sr_"+suffix, "scratch_"+suffix
	exec := func(sql string) {
		t.Helper()
		if _, err := d.Admin.Exec(ctx, sql); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	exec("CREATE ROLE " + backupRole + " LOGIN PASSWORD 'backup-test' BYPASSRLS")
	exec("GRANT pg_read_all_data TO " + backupRole)
	exec("CREATE ROLE " + scratchRole + " LOGIN PASSWORD 'scratch-test'")
	exec("CREATE DATABASE " + scratchDB + " OWNER " + scratchRole)
	t.Cleanup(func() {
		for _, sql := range []string{"DROP DATABASE " + scratchDB + " WITH (FORCE)", "DROP ROLE " + scratchRole,
			"REVOKE pg_read_all_data FROM " + backupRole, "DROP ROLE " + backupRole} {
			if _, err := d.Admin.Exec(context.Background(), sql); err != nil {
				t.Log(err)
			}
		}
	})
	as := func(role, password, database string) string {
		u, err := url.Parse(d.URL)
		if err != nil {
			t.Fatal(err)
		}
		u.User = url.UserPassword(role, password)
		if database != "" {
			u.Path = "/" + database
		}
		return u.String()
	}

	dump, err := PgDump{URL: as(backupRole, "backup-test", "")}.Dump(ctx)
	if err != nil {
		t.Fatal(err)
	}
	scratch := as(scratchRole, "scratch-test", scratchDB)
	for run := 1; run <= 2; run++ {
		rep, err := PgRestore{ScratchURL: scratch, LiveURL: d.URL}.Check(ctx, dump)
		if err != nil || rep.Entries == 0 {
			t.Fatalf("restore %d: %+v %v", run, rep, err)
		}
	}
	conn, err := pgx.Connect(ctx, scratch)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	// The restored tables force row-level security, so count inside the tenant.
	var n int
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, "SELECT set_config('app.tenant_id', $1, true)", strconv.FormatInt(tn.ID, 10)); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRow(ctx, "SELECT count(*) FROM customers").Scan(&n); err != nil || n != 1 {
		t.Fatalf("restored customers: %d %v", n, err)
	}
}
