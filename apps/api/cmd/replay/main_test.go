package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

func lookup(env map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := env[k]; return v, ok }
}

func valid() map[string]string {
	return map[string]string{
		"DATABASE_URL":               "postgres://live",
		"REPLAY_TARGET_DATABASE_URL": "postgres://scratch",
		"CHANGELOG_ARCHIVE":          "local",
		"CHANGELOG_ARCHIVE_DIR":      "/archive",
		"CHANGELOG_MASTER_KEYS":      "m1:BwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwcHBwc=",
	}
}

func TestOptions(t *testing.T) {
	o, err := options(lookup(valid()))
	if err != nil {
		t.Fatal(err)
	}
	if o.SourceURL != "postgres://live" || o.LiveURL != "postgres://live" || o.TargetURL != "postgres://scratch" {
		t.Fatalf("options = %+v", o)
	}
	env := valid()
	env["REPLAY_SOURCE_DATABASE_URL"] = "postgres://copy"
	if o, err = options(lookup(env)); err != nil || o.SourceURL != "postgres://copy" || o.LiveURL != "postgres://live" {
		t.Fatal(o.SourceURL, o.LiveURL, err)
	}
}

func TestOptionsSkipLiveCheck(t *testing.T) {
	env := valid()
	env["REPLAY_SKIP_LIVE_CHECK"] = "true"
	if _, err := options(lookup(env)); err == nil {
		t.Fatal("skipping without a copy as the source must fail")
	}
	env["REPLAY_SOURCE_DATABASE_URL"] = "postgres://copy"
	o, err := options(lookup(env))
	if err != nil || o.LiveURL != "" || o.SourceURL != "postgres://copy" {
		t.Fatal(o.LiveURL, o.SourceURL, err)
	}
	env["REPLAY_SKIP_LIVE_CHECK"] = "yes"
	if _, err := options(lookup(env)); err == nil {
		t.Fatal("any other value must fail")
	}
}

func TestOptionsBucket(t *testing.T) {
	env := valid()
	delete(env, "CHANGELOG_ARCHIVE")
	delete(env, "CHANGELOG_ARCHIVE_DIR")
	env["REPLAY_S3_BUCKET"] = "copy"
	if _, err := options(lookup(env)); err == nil {
		t.Fatal("half an S3 setting must fail")
	}
	env["REPLAY_S3_REGION"] = "us-east-1"
	env["REPLAY_S3_ACCESS_KEY_ID"] = "id"
	env["REPLAY_S3_SECRET_ACCESS_KEY"] = "secret"
	o, err := options(lookup(env))
	if _, ok := o.Store.(*archive.S3); err != nil || !ok {
		t.Fatalf("store %T: %v", o.Store, err)
	}
	env["APP_ENV"] = "production"
	if _, err := options(lookup(env)); err == nil {
		t.Fatal("production must refuse a bucket outside India")
	}
}

func TestRunRefusesHalfSettings(t *testing.T) {
	for key, value := range map[string]string{
		"DATABASE_URL":               "",
		"REPLAY_TARGET_DATABASE_URL": "",
		"CHANGELOG_ARCHIVE":          "r2",
		"CHANGELOG_ARCHIVE_DIR":      "",
		"CHANGELOG_MASTER_KEYS":      "",
	} {
		env := valid()
		env[key] = value
		err := run(context.Background(), lookup(env), slog.Default())
		if err == nil || !strings.Contains(err.Error(), strings.TrimSuffix(key, "S")) {
			t.Errorf("%s=%q: %v", key, value, err)
		}
	}
}

// With the worker's archive in a bucket, the command reads that bucket.
func TestOptionsWorkerBucket(t *testing.T) {
	env := valid()
	env["CHANGELOG_ARCHIVE"] = "s3"
	if _, err := options(lookup(env)); err == nil {
		t.Fatal("half an S3 setting must fail")
	}
	env["CHANGELOG_S3_BUCKET"] = "archive"
	env["CHANGELOG_S3_REGION"] = "us-east-1"
	env["CHANGELOG_S3_ACCESS_KEY_ID"] = "id"
	env["CHANGELOG_S3_SECRET_ACCESS_KEY"] = "secret"
	o, err := options(lookup(env))
	if _, ok := o.Store.(*archive.S3); err != nil || !ok {
		t.Fatalf("store %T: %v", o.Store, err)
	}
	env["APP_ENV"] = "production"
	if _, err := options(lookup(env)); err == nil {
		t.Fatal("production must refuse a bucket outside India")
	}
}

// The export command writes a new private file, never over an old one, and leaves none behind when it fails.
func TestRunExport(t *testing.T) {
	d := testutil.NewDB(t)
	tenant := d.SeedTenant(t, "Shop A", "a.example.test", "active")
	dir := t.TempDir()
	env := valid()
	env["DATABASE_URL"] = d.URL
	env["CHANGELOG_ARCHIVE_DIR"] = dir
	env["REPLAY_EXPORT_TENANT"] = tenant.UUID
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	if err := run(context.Background(), lookup(env), log); err == nil {
		t.Fatal("an export without a file name must fail")
	}
	out := filepath.Join(dir, "export.jsonl")
	env["REPLAY_EXPORT_FILE"] = out
	if err := run(context.Background(), lookup(env), log); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(out)
	if err != nil || !strings.Contains(string(first), "a.example.test") {
		t.Fatalf("export = %q, %v", first, err)
	}
	if st, _ := os.Stat(out); runtime.GOOS != "windows" && st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", st.Mode())
	}
	if err := run(context.Background(), lookup(env), log); err == nil {
		t.Fatal("an existing file must not be overwritten")
	}
	if again, _ := os.ReadFile(out); string(again) != string(first) {
		t.Fatal("the file changed")
	}
	env["REPLAY_EXPORT_TENANT"] = "00000000-0000-0000-0000-000000000000"
	env["REPLAY_EXPORT_FILE"] = filepath.Join(dir, "none.jsonl")
	if err := run(context.Background(), lookup(env), log); err == nil {
		t.Fatal("an unknown tenant must fail")
	}
	if _, err := os.Stat(env["REPLAY_EXPORT_FILE"]); !os.IsNotExist(err) {
		t.Fatal("a failed export left a file", err)
	}
}
