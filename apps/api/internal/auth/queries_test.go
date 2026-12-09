package auth

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The statement loader is gone: sqlc turns queries/*.sql into authdb and the build fails when they disagree.
// What stays worth checking is the naming rule, one query per file and the file named after it.
func TestEveryQueryFileIsNamedAfterItsStatement(t *testing.T) {
	files, _ := filepath.Glob("queries/*.sql")
	if len(files) == 0 {
		t.Fatal("no query files")
	}
	for _, f := range files {
		raw, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		text := string(raw)
		if n := strings.Count(text, "-- name:"); n != 1 {
			t.Errorf("%s: %d \"-- name:\" headers, want 1", f, n)
			continue
		}
		head, _, _ := strings.Cut(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
		fields := strings.Fields(strings.TrimPrefix(head, "-- name:"))
		if !strings.HasPrefix(head, "-- name:") || len(fields) != 2 || filepath.Base(f) != fields[0]+".sql" {
			t.Errorf("%s: first line must be \"-- name: <FileName> :kind\", got %q", f, head)
		}
	}
}

// Guards the same thing the old TestQueryFilesMatchCode did, now that sqlc generates the code: every query file
// has a generated method and code in this package calls it, so there are no missing and no dead queries.
// A call without a file does not compile, so the missing direction is also checked against the generated listing.
func TestQueryFilesMatchCode(t *testing.T) {
	files, _ := filepath.Glob("queries/*.sql")
	var src strings.Builder
	goFiles, _ := filepath.Glob("*.go")
	for _, f := range goFiles {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		src.Write(b)
	}
	generated := map[string]bool{}
	gen, _ := filepath.Glob("authdb/*.sql.go")
	for _, f := range gen {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`func \(q \*Queries\) (\w+)\(`).FindAllStringSubmatch(string(b), -1) {
			generated[m[1]] = true
		}
	}
	named := map[string]bool{}
	for _, f := range files {
		name := strings.TrimSuffix(filepath.Base(f), ".sql")
		named[name] = true
		if !generated[name] {
			t.Errorf("queries/%s.sql has no generated method: run npm run sqlc", name)
		}
		if !regexp.MustCompile(`\.` + name + `\(`).MatchString(src.String()) {
			t.Errorf("queries/%s.sql is never called: delete it or use it", name)
		}
	}
	for name := range generated {
		if !named[name] {
			t.Errorf("generated method %s has no queries/%s.sql: stale generated file", name, name)
		}
	}
	for _, m := range regexp.MustCompile(`authdb\.New\(\w+\)\.(\w+)\(|\bq\.(\w+)\(ctx`).FindAllStringSubmatch(src.String(), -1) {
		name := m[1] + m[2]
		if !named[name] && generated[name] {
			t.Errorf("code calls %s but queries/%s.sql is missing", name, name)
		}
	}
}
