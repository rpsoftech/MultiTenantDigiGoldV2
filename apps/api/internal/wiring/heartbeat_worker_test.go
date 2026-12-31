package wiring_test

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
)

// The worker and the export job call their addresses, and a service that refuses the calls changes nothing: the
// worker stays ready and stops cleanly.
func TestWorkerSendsHeartbeats(t *testing.T) {
	var mu sync.Mutex
	seen := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen[r.URL.Path] = true
		mu.Unlock()
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	e := newEnv(t)
	e.db.SeedTenant(t, "A", "a.test", "active")
	e.cfg.Heartbeat = config.Heartbeat{WorkerURL: srv.URL + "/worker", ExportURL: srv.URL + "/export"}
	e.cfg.Backup = config.Backup{Store: "local", Dir: t.TempDir(),
		MasterKeys: "a:" + base64.StdEncoding.EncodeToString(make([]byte, 32))}
	c := e.open(t)
	w, err := c.NewWorker()
	if err != nil {
		t.Fatal(err)
	}
	if jobs := strings.Join(w.Jobs(), ","); !strings.HasSuffix(jobs, "export.run,worker.heartbeat") {
		t.Fatalf("jobs %s", jobs)
	}
	base, stop := serve(t, c, w)
	waitFor(t, "heartbeats", func() bool {
		mu.Lock()
		defer mu.Unlock()
		return seen["/worker"] && seen["/export"]
	})
	if code, b := get(t, base+"/readyz"); code != 200 {
		t.Fatalf("readyz %d %v", code, b)
	}
	if err := stop(); err != nil {
		t.Fatalf("stop: %v", err)
	}
}
