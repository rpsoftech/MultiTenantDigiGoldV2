package main

import (
	"context"
	"log/slog"
	"strings"
	"testing"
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
