package config

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func TestHeartbeatSettings(t *testing.T) {
	load := func(set map[string]string) (Config, error) {
		set["DATABASE_URL"] = "postgres://x@localhost/x"
		return LoadFrom(func(k string) (string, bool) { v, ok := set[k]; return v, ok })
	}

	cfg, err := load(map[string]string{})
	if err != nil || cfg.Heartbeat != (Heartbeat{}) {
		t.Fatalf("heartbeats must be off by default: %v %v", cfg.Heartbeat, err)
	}

	const token = "SECRET-TOKEN"
	want := Heartbeat{
		WorkerURL: "https://ping.example.test/w/" + token,
		BackupURL: "http://10.0.0.2:3001/api/push/" + token + "?status=up",
		ExportURL: "https://ping.example.test/e/" + token,
	}
	cfg, err = load(map[string]string{"HEARTBEAT_WORKER_URL": want.WorkerURL,
		"HEARTBEAT_BACKUP_URL": want.BackupURL, "HEARTBEAT_EXPORT_URL": want.ExportURL})
	if err != nil || cfg.Heartbeat != want {
		t.Fatalf("addresses not loaded: %v", err)
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{fmt.Sprintf("%v %+v %#v", cfg, cfg, cfg), string(raw),
		cfg.Heartbeat.LogValue().String()} {
		if strings.Contains(s, token) {
			t.Fatalf("address printed: %s", s)
		}
	}

	for _, key := range []string{"HEARTBEAT_WORKER_URL", "HEARTBEAT_BACKUP_URL", "HEARTBEAT_EXPORT_URL"} {
		for _, bad := range []string{token, "ftp://host/" + token, "https:///" + token, "http://%zz/" + token} {
			_, err := load(map[string]string{key: bad})
			if err == nil || !strings.Contains(err.Error(), key) {
				t.Fatalf("%s=%q: got %v", key, bad, err)
			}
			if strings.Contains(err.Error(), token) {
				t.Fatalf("address in the error: %v", err)
			}
		}
	}
}
