package rates

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newHTTP(t *testing.T, now time.Time) (http.Handler, RedisStore) {
	t.Helper()
	store, _ := newStore(t)
	ing := &Ingestor{Store: store, Cal: DefaultCalendar(), Now: func() time.Time { return now }}
	return HTTP{Ingestor: ing, IngestToken: "s3cret"}.Handler(), store
}

func post(h http.Handler, token, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/internal/rates", strings.NewReader(body))
	if token != "" {
		req.Header.Set("X-Internal-Token", token)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestIngestEndpoint(t *testing.T) {
	now := ist(t, "2026-12-07 12:00")
	h, _ := newHTTP(t, now)
	asOf := now.Add(-time.Second).UTC().Format(time.RFC3339)
	cases := []struct {
		name, token, body string
		status            int
	}{
		{"no token looks like a missing route", "", `{"metal":"gold","rate_paise_g":7500000}`, 404},
		{"wrong token", "nope", `{"metal":"gold","rate_paise_g":7500000}`, 404},
		{"bad json", "s3cret", `{`, 400},
		{"unknown metal", "s3cret", `{"metal":"tin","rate_paise_g":100}`, 422},
		{"zero rate", "s3cret", `{"metal":"gold","rate_paise_g":0}`, 422},
		{"float rate refused", "s3cret", `{"metal":"gold","rate_paise_g":7500000.5}`, 400},
		{"ok", "s3cret", `{"metal":"gold","rate_paise_g":7500000,"as_of":"` + asOf + `"}`, 202},
		{"older refused", "s3cret", `{"metal":"gold","rate_paise_g":7400000,"as_of":"` + now.Add(-time.Hour).UTC().Format(time.RFC3339) + `"}`, 409},
		{"future refused", "s3cret", `{"metal":"gold","rate_paise_g":7400000,"as_of":"` + now.Add(time.Hour).UTC().Format(time.RFC3339) + `"}`, 422},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if rec := post(h, c.token, c.body); rec.Code != c.status {
				t.Fatalf("status %d want %d body %s", rec.Code, c.status, rec.Body)
			}
		})
	}
}

func TestIngestDisabledWithoutToken(t *testing.T) {
	store, _ := newStore(t)
	h := HTTP{Ingestor: &Ingestor{Store: store, Cal: DefaultCalendar()}}.Handler()
	if rec := post(h, "anything", `{"metal":"gold","rate_paise_g":1}`); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("status %d", rec.Code)
	}
}

func TestHealthz(t *testing.T) {
	h, _ := newHTTP(t, time.Now())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "ok") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
}

func TestReadyzReportsRedis(t *testing.T) {
	store, mr := newStore(t)
	h := HTTP{Ingestor: &Ingestor{Store: store}, Redis: redisPing{store}}.Handler()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
	if rec.Code != 200 {
		t.Fatalf("up: %d", rec.Code)
	}
	mr.Close()
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/readyz", nil))
	if rec.Code != 503 {
		t.Fatalf("down: %d", rec.Code)
	}
}
