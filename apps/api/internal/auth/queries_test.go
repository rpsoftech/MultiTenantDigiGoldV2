package auth

import (
	"os"
	"path/filepath"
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
