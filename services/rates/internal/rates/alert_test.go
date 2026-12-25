package rates

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStaleRatesAreAlertedOncePerOutage(t *testing.T) {
	ctx := context.Background()
	store, _ := newStore(t)
	c := &clock{t: ist(t, "2026-12-07 12:00")}
	logs := &syncBuffer{}
	hub := NewHub(&Hub{Store: store, Cal: DefaultCalendar(), MaxAge: 90 * time.Second, Now: c.Now,
		Log: slog.New(slog.NewTextHandler(logs, nil))})
	t.Cleanup(hub.Close)
	ing := &Ingestor{Store: store, Cal: DefaultCalendar(), Pub: hub, Now: c.Now}
	srv := httptest.NewServer(HTTP{Ingestor: ing, Hub: hub}.Handler())
	t.Cleanup(srv.Close)

	status := func() string {
		t.Helper()
		resp, err := http.Get(srv.URL + "/ratesz")
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("status %d", resp.StatusCode)
		}
		var b bytes.Buffer
		if _, err := b.ReadFrom(resp.Body); err != nil {
			t.Fatal(err)
		}
		return strings.TrimSpace(b.String())
	}
	alerts := func() int { return strings.Count(logs.String(), `level=ERROR msg="ALERT no fresh rate`) }
	send := func(age time.Duration) {
		t.Helper()
		if err := ing.Ingest(ctx, Rate{Gold, 7_500_000, c.Now().Add(-age)}); err != nil {
			t.Fatal(err)
		}
	}

	// Market open and nothing has ever arrived.
	if got := status(); got != `{"metals":["gold","silver"],"status":"stale"}` {
		t.Fatalf("no rate at all: %s", got)
	}
	// Silver has a rate too, dated far enough ahead never to be the stale one: the rest is about gold.
	send(0)
	if got := status(); got != `{"metals":["silver"],"status":"stale"}` {
		t.Fatalf("gold is fresh, silver never came: %s", got)
	}
	if err := store.Save(ctx, Rate{Silver, 90_000, c.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	c.Set(c.Now().Add(89 * time.Second))
	hub.Maintain(ctx)
	if got := status(); got != `{"status":"fresh"}` || alerts() != 0 {
		t.Fatalf("inside the limit: %s, %d alerts", got, alerts())
	}

	c.Set(c.Now().Add(2 * time.Second))
	hub.Maintain(ctx)
	hub.Maintain(ctx)
	if got := status(); got != `{"metals":["gold"],"status":"stale"}` || alerts() != 1 {
		t.Fatalf("outside the limit: %s, %d alerts", got, alerts())
	}

	// A feed that sends old timestamps is still the same outage.
	send(90*time.Second + time.Millisecond)
	hub.Maintain(ctx)
	if alerts() != 1 || strings.Contains(logs.String(), "fresh rates again") {
		t.Fatalf("an old rate ended the outage: %s", logs.String())
	}

	send(0)
	hub.Maintain(ctx)
	if got := status(); got != `{"status":"fresh"}` || !strings.Contains(logs.String(), "fresh rates again") {
		t.Fatalf("after the feed came back: %s, %s", got, logs.String())
	}
	c.Set(c.Now().Add(91 * time.Second))
	hub.Maintain(ctx)
	if alerts() != 2 {
		t.Fatalf("a second outage was not alerted: %d", alerts())
	}

	// Outside market hours an old rate is expected.
	c.Set(ist(t, "2026-12-07 23:45"))
	hub.Maintain(ctx)
	if got := status(); got != `{"status":"fresh"}` || alerts() != 2 {
		t.Fatalf("market closed: %s, %d alerts", got, alerts())
	}
}

func TestRateStatusWhenRedisIsDown(t *testing.T) {
	store, mr := newStore(t)
	c := &clock{t: ist(t, "2026-12-07 12:00")}
	hub := NewHub(&Hub{Store: store, Cal: DefaultCalendar(), Now: c.Now, Log: slog.New(slog.DiscardHandler)})
	t.Cleanup(hub.Close)
	mr.Close()
	w := httptest.NewRecorder()
	HTTP{Hub: hub}.Handler().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/ratesz", nil))
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d %s", w.Code, w.Body)
	}
}
