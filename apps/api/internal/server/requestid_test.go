package server_test

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

// Every response carries a fresh request id, also on errors, and a client cannot choose it: the id ends up in the
// change log, so a forged one would make a write look like part of another request.
func TestEveryResponseHasItsOwnRequestID(t *testing.T) {
	app := unitApp(nil, nil, true)
	seen := map[string]bool{}
	for _, tc := range []struct{ host, path string }{
		{"unknown.test", "/healthz"},
		{"unknown.test", "/no-such-route"},
		{"active.test", "/healthz"},
	} {
		req := httptest.NewRequest("GET", tc.path, nil)
		req.Host = tc.host
		req.Header.Set("X-Request-ID", "client-chosen")
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		id := resp.Header.Get("X-Request-ID")
		if id == "client-chosen" {
			t.Fatalf("%s: the client's request id was used", tc.path)
		}
		if _, err := uuid.Parse(id); err != nil {
			t.Fatalf("%s: request id %q is not a uuid", tc.path, id)
		}
		if seen[id] {
			t.Fatalf("request id %s repeated", id)
		}
		seen[id] = true
	}
}
