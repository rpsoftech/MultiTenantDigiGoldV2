package backup

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/s3test"
)

// Backups, retention and the restore test run against a bucket, with a proxy in front that can break uploads.
func TestBackupsInABucket(t *testing.T) {
	o, _ := s3test.Bucket(t)
	target, err := url.Parse(o.Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	var broken atomic.Bool
	var deletes atomic.Int32
	proxy := httputil.NewSingleHostReverseProxy(target) // keeps the Host header, which the signature covers
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodDelete {
			deletes.Add(1)
		}
		if r.Method == http.MethodPut && broken.Load() {
			http.Error(w, "upload refused", http.StatusForbidden)
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	defer srv.Close()
	o.Endpoint = srv.URL
	store, err := archive.NewS3(o)
	if err != nil {
		t.Fatal(err)
	}

	s, _, dump, clk := newService(t, at(2026, 12, 21, 0))
	s.Store, s.Restorer = store, &FakeRestorer{Want: dump.Data}
	s.KeepHourly = 3
	ctx := context.Background()
	for range 5 {
		if _, err := s.Run(ctx); err != nil {
			t.Fatal(err)
		}
		clk.Add(time.Hour)
	}
	hourly, err := store.List(ctx, "backups/hourly/")
	if err != nil || len(hourly) != 3 || !strings.HasSuffix(hourly[0], "02.dump.enc") {
		t.Fatalf("retention in the bucket: %v %v", hourly, err)
	}
	v, ran, err := s.VerifyLatest(ctx)
	if err != nil || !ran || v.Key != hourly[2] || v.SHA256 != sum(dump.Data) {
		t.Fatalf("restore test from the bucket: %+v %v %v", v, ran, err)
	}

	// Retention is tightened, so a run that pruned despite its failed upload would remove two of the three.
	s.KeepHourly = 1
	broken.Store(true)
	before := deletes.Load()
	if _, err := s.Run(ctx); err == nil {
		t.Fatal("a failed upload must be an error")
	}
	if after, err := store.List(ctx, "backups/hourly/"); err != nil || len(after) != 3 || deletes.Load() != before {
		t.Fatalf("a failed upload removed backups: %v %v", after, err)
	}
}
