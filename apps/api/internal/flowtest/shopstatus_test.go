package flowtest

import (
	"context"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// setShopStatus changes the status of a shop and rebuilds the app, so no cached status is used.
func setShopStatus(t *testing.T, e *Env, tn testutil.Tenant, status string) {
	t.Helper()
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE tenants SET status = $2::text::tenant_status_t WHERE id = $1`, tn.ID, status); err != nil {
		t.Fatal(err)
	}
	d := e.Deps
	d.Resolver = &tenancy.Resolver{Store: tenancy.PGStore{Pool: e.DB.App}}
	app, err := server.New(d)
	if err != nil {
		t.Fatal(err)
	}
	e.App = app
}
