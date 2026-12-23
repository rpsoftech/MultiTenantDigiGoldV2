package testutil

import (
	"testing"
	"testing/fstest"
	"time"
)

func TestTemplateNameFollowsMigrationsAndMonth(t *testing.T) {
	dec := time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC)
	name := func(now time.Time, files map[string]string) string {
		t.Helper()
		m := fstest.MapFS{}
		for n, body := range files {
			m[n] = &fstest.MapFile{Data: []byte(body)}
		}
		got, err := templateName(m, now)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	base := name(dec, map[string]string{"0001_a.sql": "SELECT 1;"})
	if got := name(dec.Add(-48*time.Hour), map[string]string{"0001_a.sql": "SELECT 1;", "README.md": "x"}); got != base {
		t.Errorf("same migrations in the same month: %s and %s", base, got)
	}
	for why, got := range map[string]string{
		"edited file":  name(dec, map[string]string{"0001_a.sql": "SELECT 2;"}),
		"renamed file": name(dec, map[string]string{"0002_a.sql": "SELECT 1;"}),
		"new file":     name(dec, map[string]string{"0001_a.sql": "SELECT 1;", "0002_b.sql": ""}),
		"next month":   name(dec.Add(2*time.Hour), map[string]string{"0001_a.sql": "SELECT 1;"}),
	} {
		if got == base {
			t.Errorf("%s: still %s", why, got)
		}
	}
}

func TestNewDBCopiesAreSeparate(t *testing.T) {
	a, b := NewDB(t), NewDB(t)
	a.SeedTenant(t, "Shop A", "a.test", "active")
	for db, want := range map[*DB]int{a: 1, b: 0} {
		var n int
		if err := db.Admin.QueryRow(t.Context(), "SELECT count(*) FROM tenants").Scan(&n); err != nil {
			t.Fatal(err)
		}
		if n != want {
			t.Errorf("tenants = %d, want %d", n, want)
		}
	}
}
