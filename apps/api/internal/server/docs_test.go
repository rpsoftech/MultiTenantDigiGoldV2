package server_test

import (
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
)

func docsApp(t *testing.T, flag string) (int, int) {
	t.Setenv("API_DOCS_ENABLED", flag)
	app := mustNew(t, server.Deps{Logger: quiet, DB: pinger{}, Resolver: &tenancy.Resolver{Store: memStore{}}})
	spec, _ := do(t, app, "GET", "any.test", "/openapi.yaml")
	page, _ := do(t, app, "GET", "any.test", "/docs")
	return spec, page
}

func TestDocsOffByDefault(t *testing.T) {
	if spec, page := docsApp(t, ""); spec != 404 || page != 404 {
		t.Fatalf("docs routes exist without the flag: spec=%d page=%d", spec, page)
	}
}

func TestDocsServedWhenEnabled(t *testing.T) {
	if spec, page := docsApp(t, "true"); spec != 200 || page != 200 {
		t.Fatalf("docs routes missing with the flag: spec=%d page=%d", spec, page)
	}
}
