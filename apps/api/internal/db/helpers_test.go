package db_test

import (
	"io/fs"
	"os"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

func osDirFS(t *testing.T) fs.FS {
	t.Helper()
	return os.DirFS(testutil.MigrationsDir())
}

func readAll(fsys fs.FS) (map[string][]byte, error) {
	out := map[string][]byte{}
	names, err := fs.Glob(fsys, "*.sql")
	if err != nil {
		return nil, err
	}
	for _, n := range names {
		b, err := fs.ReadFile(fsys, n)
		if err != nil {
			return nil, err
		}
		out[n] = b
	}
	return out, nil
}
