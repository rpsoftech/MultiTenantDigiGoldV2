package wiring

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
)

func TestBackupStoreSettings(t *testing.T) {
	const secret = "very-secret-access-key-value"
	base := map[string]string{
		"DATABASE_URL": "postgres://x@localhost/x", "APP_ENV": "production", "BACKUP_STORE": "s3",
		"BACKUP_MASTER_KEYS": "a:YWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWFhYWE=",
		"BACKUP_S3_REGION":   "ap-south-1", "BACKUP_S3_BUCKET": "backups",
		"BACKUP_S3_ACCESS_KEY_ID": "AKIDVERYSECRETID", "BACKUP_S3_SECRET_ACCESS_KEY": secret,
	}
	for name, tc := range map[string]struct {
		set  map[string]string
		want string // part of the error, "" for a service
	}{
		"aws in india":            {},
		"other store in india":    {set: map[string]string{"BACKUP_S3_ENDPOINT": "https://objects.example.in"}},
		"outside india":           {set: map[string]string{"BACKUP_S3_REGION": "us-east-1"}, want: "not in India"},
		"plain http":              {set: map[string]string{"BACKUP_S3_ENDPOINT": "http://objects.example.in"}, want: "https"},
		"outside india on a test": {set: map[string]string{"APP_ENV": "staging", "BACKUP_S3_REGION": "us-east-1"}},
		"no bucket":               {set: map[string]string{"BACKUP_S3_BUCKET": ""}, want: "bucket"},
		"no secret":               {set: map[string]string{"BACKUP_S3_SECRET_ACCESS_KEY": ""}, want: "secret access key"},
		"no master keys":          {set: map[string]string{"BACKUP_MASTER_KEYS": ""}, want: "BACKUP_MASTER_KEYS"},
	} {
		t.Run(name, func(t *testing.T) {
			cfg, err := config.LoadFrom(func(k string) (string, bool) {
				if v, ok := tc.set[k]; ok {
					return v, true
				}
				v, ok := base[k]
				return v, ok
			})
			if err != nil {
				t.Fatal(err)
			}
			var logs bytes.Buffer
			log := slog.New(slog.NewTextHandler(&logs, nil))
			svc, err := newBackup(cfg, nil, log)
			log.LogAttrs(context.Background(), slog.LevelInfo, "built", slog.Any("error", err))
			switch {
			case tc.want == "" && (err != nil || svc == nil || svc.Store == nil):
				t.Fatalf("no service: %v", err)
			case tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)):
				t.Fatalf("want an error with %q, got %v", tc.want, err)
			}
			if strings.Contains(logs.String(), secret) || strings.Contains(logs.String(), "AKIDVERYSECRETID") {
				t.Fatalf("credentials logged: %s", logs.String())
			}
		})
	}
}
