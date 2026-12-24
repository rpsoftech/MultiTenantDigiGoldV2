package backup

import (
	"context"
	"net/url"
	"strings"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// The restore test empties its scratch database. Every URL below names the live database, spelled in another way, or
// leaves it unknown.
func TestRestoreCheckRefusesTheLiveDatabase(t *testing.T) {
	needPgClient(t)
	live := testutil.NewDB(t)
	live.SeedTenant(t, "Shop", "shop.example.com", "active")
	ctx := context.Background()
	dump, err := PgDump{URL: live.URL}.Dump(ctx)
	if err != nil {
		t.Fatal(err)
	}
	with := func(change func(*url.URL)) string {
		u, err := url.Parse(live.URL)
		if err != nil {
			t.Fatal(err)
		}
		change(u)
		return u.String()
	}
	param := func(k, v string) string {
		return with(func(u *url.URL) {
			q := u.Query()
			q.Set(k, v)
			u.RawQuery = q.Encode()
		})
	}
	spelled := param("application_name", "scratch")
	other := testutil.NewDB(t)

	for name, tc := range map[string]struct {
		check PgRestore
		want  string
	}{
		"another parameter":        {PgRestore{ScratchURL: spelled, LiveURL: live.URL}, "is the live database"},
		"same as the backup url":   {PgRestore{ScratchURL: spelled, LiveURL: other.URL, DumpURL: live.URL}, "is the live database"},
		"database in a parameter":  {PgRestore{ScratchURL: param("dbname", "x"), LiveURL: live.URL}, "before the ?"},
		"no live url":              {PgRestore{ScratchURL: spelled}, "needs the live database url"},
		"live cannot be connected": {PgRestore{ScratchURL: spelled, LiveURL: with(func(u *url.URL) { u.Path = "/no_such_database" })}, "cannot tell"},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := tc.check.Check(ctx, dump); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("want a refusal with %q, got %v", tc.want, err)
			}
			var n int
			if err := live.Admin.QueryRow(ctx, `SELECT count(*) FROM tenants`).Scan(&n); err != nil || n != 1 {
				t.Fatalf("live data after the check: %d tenants, %v", n, err)
			}
		})
	}
}
