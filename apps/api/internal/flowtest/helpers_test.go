package flowtest

import (
	"net/http"
	"net/http/httptest"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
)

// serverWithout builds the app with auth but neither flow service.
func serverWithout(e *Env) (*fiber.App, error) {
	return server.New(server.Deps{
		Logger: Quiet, DB: e.DB.App, Auth: e.Auth, Pricing: e.Pricing,
		Resolver: &tenancy.Resolver{Store: tenancy.PGStore{Pool: e.DB.App}},
	})
}

func newReq(method, host, path, token string) *http.Request {
	r := httptest.NewRequest(method, path, nil)
	r.Host = host
	r.Header.Set("Authorization", "Bearer "+token)
	return r
}
