package auth

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"testing/fstest"
)

// Every sqlText("X") call in the code must have a queries/X.sql file, and every file must be used.
func TestQueryFilesMatchCode(t *testing.T) {
	src, err := os.ReadFile("service.go")
	if err != nil {
		t.Fatal(err)
	}
	used := map[string]bool{}
	for _, m := range regexp.MustCompile(`sqlText\("(\w+)"\)`).FindAllStringSubmatch(string(src), -1) {
		used[m[1]] = true
	}
	for _, m := range regexp.MustCompile(`"(Revoke\w+Sessions|RevokeSessionByUUID)"`).FindAllStringSubmatch(string(src), -1) {
		used[m[1]] = true
	}
	for name := range used {
		if _, ok := queries[name]; !ok {
			t.Errorf("code uses %s but queries/%s.sql is missing", name, name)
		}
	}
	for name := range queries {
		if !used[name] {
			t.Errorf("queries/%s.sql is not used", name)
		}
	}
	files, _ := filepath.Glob("queries/*.sql")
	if len(files) != len(queries) {
		t.Errorf("%d files, %d queries", len(files), len(queries))
	}
}

func TestEveryQueryFileIsNamedAfterItsStatement(t *testing.T) {
	files, _ := filepath.Glob("queries/*.sql")
	for _, f := range files {
		raw, _ := os.ReadFile(f)
		name, _, err := parseQuery(string(raw))
		if err != nil || filepath.Base(f) != name+".sql" {
			t.Errorf("%s: name %q err %v", f, name, err)
		}
	}
}

func TestParseQueryRejectsBadFiles(t *testing.T) {
	for _, raw := range []string{"", "SELECT 1;", "-- name: X\nSELECT 1;", "-- name: X :one\n  ;", "-- name: X :one"} {
		if _, _, err := parseQuery(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
	name, sql, err := parseQuery("-- name: GetX :one\nSELECT 1;\n")
	if err != nil || name != "GetX" || sql != "SELECT 1" {
		t.Fatalf("%q %q %v", name, sql, err)
	}
}

func TestMustLoadQueriesPanicsOnDuplicates(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic")
		}
	}()
	mustLoadQueries(fstest.MapFS{
		"queries/a.sql": {Data: []byte("-- name: X :one\nSELECT 1;")},
		"queries/b.sql": {Data: []byte("-- name: X :one\nSELECT 2;")},
	})
}

func TestUnknownQueryPanics(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic")
		}
	}()
	sqlText("Nope")
}
