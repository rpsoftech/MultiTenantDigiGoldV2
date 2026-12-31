package wiring

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
)

func TestMediaStoreSettings(t *testing.T) {
	const secret = "very-secret-access-key-value"
	base := map[string]string{
		"DATABASE_URL": "postgres://x@localhost/x", "APP_ENV": "production", "MEDIA_STORE": "s3",
		"MEDIA_S3_REGION": "ap-south-1", "MEDIA_S3_BUCKET": "pictures",
		"MEDIA_S3_ACCESS_KEY_ID": "AKIDVERYSECRETID", "MEDIA_S3_SECRET_ACCESS_KEY": secret,
	}
	for name, tc := range map[string]struct {
		set  map[string]string
		want string // part of the error, "" for a service
		off  bool
	}{
		"aws in india":            {},
		"other store in india":    {set: map[string]string{"MEDIA_S3_ENDPOINT": "https://objects.example.in"}},
		"outside india":           {set: map[string]string{"MEDIA_S3_REGION": "us-east-1"}, want: "not in India"},
		"plain http":              {set: map[string]string{"MEDIA_S3_ENDPOINT": "http://objects.example.in"}, want: "https"},
		"outside india on a test": {set: map[string]string{"APP_ENV": "staging", "MEDIA_S3_REGION": "us-east-1"}},
		"no bucket":               {set: map[string]string{"MEDIA_S3_BUCKET": ""}, want: "bucket"},
		"no secret":               {set: map[string]string{"MEDIA_S3_SECRET_ACCESS_KEY": ""}, want: "secret access key"},
		"off":                     {set: map[string]string{"MEDIA_STORE": ""}, off: true},
		"local":                   {set: map[string]string{"MEDIA_STORE": "local", "MEDIA_DIR": t.TempDir()}},
		"local without a folder":  {set: map[string]string{"MEDIA_STORE": "local", "MEDIA_DIR": ""}, want: "MEDIA_DIR"},
		"relative folder":         {set: map[string]string{"MEDIA_STORE": "local", "MEDIA_DIR": "pictures"}, want: "MEDIA_DIR"},
		"unknown store":           {set: map[string]string{"MEDIA_STORE": "ftp"}, want: "not supported"},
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
			svc, err := newMedia(cfg, nil, log)
			log.LogAttrs(context.Background(), slog.LevelInfo, "built", slog.Any("error", err))
			switch {
			case tc.want != "":
				if err == nil || !strings.Contains(err.Error(), tc.want) {
					t.Fatalf("want an error with %q, got %v", tc.want, err)
				}
			case err != nil || svc == nil:
				t.Fatalf("no service: %v", err)
			case svc.Enabled() == tc.off:
				t.Fatalf("enabled = %v", svc.Enabled())
			}
			if strings.Contains(logs.String(), secret) || strings.Contains(logs.String(), "AKIDVERYSECRETID") {
				t.Fatalf("credentials logged: %s", logs.String())
			}
		})
	}
}
