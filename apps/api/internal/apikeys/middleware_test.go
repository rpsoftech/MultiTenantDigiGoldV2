package apikeys

import (
	"context"
	"io"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// A lapsed shop may still be read with its key. The request context must say so: a context that calls the shop
// active would let code further down treat it as writable.
func TestRequireKeyKeepsALapsedShopsStatus(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "Shop", "shop.test", "active")
	svc := &Service{Pool: d.App, Tenants: tenancy.PGStore{Pool: d.App}}
	_, key, err := svc.Create(db.WithTenantID(context.Background(), tn.ID), Actor{}, "erp", []string{ScopeWebhooksRead})
	if err != nil {
		t.Fatal(err)
	}
	var seen tenancy.Status
	app := fiber.New()
	app.Get("/x", svc.RequireKey(nil), func(c fiber.Ctx) error {
		cur, _ := tenancy.FromContext(c.Context())
		seen = cur.Status
		return c.SendStatus(fiber.StatusNoContent)
	})
	for _, status := range []tenancy.Status{tenancy.StatusActive, tenancy.StatusLapsed} {
		if _, err := d.Admin.Exec(context.Background(), `UPDATE tenants SET status = $1 WHERE id = $2`, string(status), tn.ID); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("GET", "/x", nil)
		req.Header.Set("Authorization", "Bearer "+key.Reveal())
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		if resp.StatusCode != 204 || seen != status {
			t.Fatalf("shop %s: response %d, context status %q", status, resp.StatusCode, seen)
		}
	}
}
