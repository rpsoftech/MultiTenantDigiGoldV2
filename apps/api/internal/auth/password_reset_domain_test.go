package auth_test

import (
	"context"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

// A shop that moved to another domain gets links on the new one, also when the request still came in on the old one.
func TestResetLinkUsesThePrimaryDomain(t *testing.T) {
	e := newEnv(t, auth.Config{})
	rec := &notify.Recorder{}
	auth.PasswordResetMailer{DB: e.DB.App, Providers: []notify.Provider{rec}, Log: quiet, Now: e.Clock.Now}.Register(e.Events.Consumer)
	e.seedStaff(t, e.A, "c@a.test", "counter_staff")
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE tenant_domains SET is_primary = false WHERE tenant_id = $1`, e.A.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.DB.Admin.Exec(context.Background(),
		`INSERT INTO tenant_domains (tenant_id, domain, is_primary) VALUES ($1, 'new.a.test', true)`, e.A.ID); err != nil {
		t.Fatal(err)
	}

	if status, code := e.forgot(t, "a.test", "c@a.test"); status != 202 {
		t.Fatalf("forgot: %d %s", status, code)
	}
	e.Events.Settle(t)
	if n := rec.MessageCount(); n != 1 {
		t.Fatalf("messages: %d", n)
	}
	found := resetLink.FindStringSubmatch(rec.Messages[0].Text)
	if found == nil || found[1] != "new.a.test" {
		t.Fatalf("link does not use the primary domain: %q", rec.Messages[0].Text)
	}
	// The link works on the domain it points to.
	if status, code := e.reset(t, "new.a.test", found[2], nextPassword); status != 204 {
		t.Fatalf("reset: %d %s", status, code)
	}
}
