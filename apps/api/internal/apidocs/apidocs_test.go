package apidocs_test

import (
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/apidocs"
)

func get(t *testing.T, app *fiber.App, path string) (int, string, string) {
	t.Helper()
	resp, err := app.Test(httptest.NewRequest("GET", path, nil), fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Get("Content-Type"), string(b)
}

func TestDisabledRegistersNothing(t *testing.T) {
	app := fiber.New()
	apidocs.Mount(app, false)
	for _, p := range []string{"/docs", "/openapi.yaml"} {
		if code, _, _ := get(t, app, p); code != 404 {
			t.Errorf("%s = %d, want 404", p, code)
		}
	}
}

func TestEnabledServesSpecAndPage(t *testing.T) {
	app := fiber.New()
	apidocs.Mount(app, true)

	code, ct, body := get(t, app, "/openapi.yaml")
	if code != 200 || !strings.Contains(ct, "yaml") {
		t.Fatalf("spec = %d %q", code, ct)
	}
	if !strings.HasPrefix(body, "openapi: 3") || !strings.Contains(body, "/v1/tenant:") {
		t.Errorf("unexpected spec body: %.60q", body)
	}

	code, ct, body = get(t, app, "/docs")
	if code != 200 || !strings.Contains(ct, "text/html") {
		t.Fatalf("docs = %d %q", code, ct)
	}
	if !strings.Contains(body, `url: "openapi.yaml"`) || !strings.Contains(body, "integrity=") {
		t.Error("docs page does not load the spec or pins no integrity hash")
	}
}

func TestSpecEmbedded(t *testing.T) {
	if len(apidocs.Spec()) == 0 {
		t.Fatal("embedded spec is empty")
	}
}
