package archive_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
)

// Every adapter keeps the same contract, so the shipping job works the same on any of them.
func TestStoresKeepTheSameContract(t *testing.T) {
	stores := map[string]func(t *testing.T) archive.Store{
		"local":  func(t *testing.T) archive.Store { return archive.Local{Dir: t.TempDir()} },
		"memory": func(t *testing.T) archive.Store { return archive.NewMemory() },
	}
	for name, mk := range stores {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			s := mk(t)
			if _, err := s.Get(ctx, "changelog/a/2026/12/1-2.jsonl.zst.enc"); !errors.Is(err, archive.ErrNotFound) {
				t.Fatalf("get of a missing key: %v", err)
			}
			for _, k := range []string{"changelog/b/2026/12/3-4.bin", "changelog/a/2026/12/1-2.bin", "other/x.bin"} {
				if err := s.Put(ctx, k, []byte("v1 "+k)); err != nil {
					t.Fatal(err)
				}
			}
			if err := s.Put(ctx, "changelog/a/2026/12/1-2.bin", []byte("v2")); err != nil {
				t.Fatal(err)
			}
			if b, err := s.Get(ctx, "changelog/a/2026/12/1-2.bin"); err != nil || string(b) != "v2" {
				t.Fatalf("put did not replace: %q %v", b, err)
			}
			if keys, err := s.List(ctx, "changelog/nobody/"); err != nil || len(keys) != 0 {
				t.Fatalf("list of a missing folder = %v %v", keys, err)
			}
			if keys, err := s.List(ctx, "changelog/b/"); err != nil || len(keys) != 1 || keys[0] != "changelog/b/2026/12/3-4.bin" {
				t.Fatalf("list of one tenant = %v %v", keys, err)
			}
			if keys, err := s.List(ctx, "changelog/a/2026/12/1-"); err != nil || len(keys) != 1 {
				t.Fatalf("list by a name prefix = %v %v", keys, err)
			}
			keys, err := s.List(ctx, "changelog/")
			if err != nil || strings.Join(keys, ",") != "changelog/a/2026/12/1-2.bin,changelog/b/2026/12/3-4.bin" {
				t.Fatalf("list = %v %v", keys, err)
			}
			if err := s.Delete(ctx, "changelog/a/2026/12/1-2.bin"); err != nil {
				t.Fatal(err)
			}
			if err := s.Delete(ctx, "changelog/a/2026/12/1-2.bin"); !errors.Is(err, archive.ErrNotFound) {
				t.Fatalf("second delete: %v", err)
			}
			// A caller's buffer is not shared with the store.
			body := []byte("abc")
			if err := s.Put(ctx, "k/one", body); err != nil {
				t.Fatal(err)
			}
			body[0] = 'X'
			if b, _ := s.Get(ctx, "k/one"); !bytes.Equal(b, []byte("abc")) {
				t.Fatalf("store kept the caller's buffer: %q", b)
			}
		})
	}
}

// A key cannot leave the archive folder or prefix.
func TestBadKeysAreRefused(t *testing.T) {
	dir := t.TempDir()
	stores := []archive.Store{archive.Local{Dir: filepath.Join(dir, "a")}, archive.NewMemory()}
	for _, s := range stores {
		for _, k := range []string{"", "/abs", "../up", "a/../../up", "a//b", "a/./b", "A/b", "a/b/", "a b", `a\b`, "a/..x"} {
			if err := s.Put(context.Background(), k, []byte("x")); err == nil {
				t.Errorf("%T accepted key %q", s, k)
			}
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "up")); err == nil {
		t.Fatal("a key wrote outside the folder")
	}
}

// A local object is readable by the worker's user only.
func TestLocalFilesArePrivate(t *testing.T) {
	dir := t.TempDir()
	s := archive.Local{Dir: dir}
	if err := s.Put(context.Background(), "changelog/a/f.bin", []byte("x")); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dir, "changelog", "a", "f.bin"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 { // Windows has no Unix permission bits
		t.Fatalf("mode %v, want 0600", fi.Mode().Perm())
	}
	left, _ := filepath.Glob(filepath.Join(dir, "changelog", "a", ".put-*"))
	if len(left) != 0 {
		t.Fatalf("temporary files left behind: %v", left)
	}
}

func TestExistsTellsStoredFromMissingWithoutReading(t *testing.T) {
	stores := map[string]archive.Store{"local": archive.Local{Dir: t.TempDir()}, "memory": archive.NewMemory()}
	for name, s := range stores {
		ctx := context.Background()
		if ok, err := s.Exists(ctx, "a/b.bin"); err != nil || ok {
			t.Errorf("%s: missing object: %v %v", name, ok, err)
		}
		if err := s.Put(ctx, "a/b.bin", []byte("x")); err != nil {
			t.Fatal(err)
		}
		if ok, err := s.Exists(ctx, "a/b.bin"); err != nil || !ok {
			t.Errorf("%s: stored object: %v %v", name, ok, err)
		}
		if ok, _ := s.Exists(ctx, "a"); ok {
			t.Errorf("%s: a folder is not an object", name)
		}
		if _, err := s.Exists(ctx, "../up"); err == nil {
			t.Errorf("%s: a bad key must be refused", name)
		}
		if err := s.Delete(ctx, "a/b.bin"); err != nil {
			t.Fatal(err)
		}
		if ok, _ := s.Exists(ctx, "a/b.bin"); ok {
			t.Errorf("%s: deleted object still exists", name)
		}
	}
}
