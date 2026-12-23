package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

func TestCreateSuperAdminCommand(t *testing.T) {
	d := testutil.NewDB(t)
	cfg := config.Config{DatabaseURL: d.URL, DatabaseRole: "digigold_app"}
	run := func(password string, args ...string) (string, error) {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		defer r.Close()
		if _, err := w.WriteString(password + "\n"); err != nil {
			t.Fatal(err)
		}
		w.Close()
		var out, errOut bytes.Buffer
		err = createSuperAdmin(context.Background(), cfg, args, r, &out, &errOut)
		return out.String() + errOut.String(), err
	}
	const password = "a long enough password"
	out, err := run(password, "--email", "Boss@Platform.test", "--role", "god")
	if err != nil || !strings.Contains(out, "boss@platform.test") || strings.Contains(out, password) {
		t.Fatalf("create: %v %q", err, out)
	}
	for name, c := range map[string][]string{
		"again":       {"--email", "boss@platform.test", "--role", "god"},
		"bad role":    {"--email", "x@platform.test", "--role", "owner"},
		"no role":     {"--email", "x@platform.test"},
		"a password?": {"--email", "x@platform.test", "--role", "god", "--password", password},
	} {
		if _, err := run(password, c...); err == nil || strings.Contains(err.Error(), password) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := run("short", "--email", "y@platform.test", "--role", "support"); err == nil {
		t.Error("a short password was accepted")
	}
	var n, audited int
	if err := d.Admin.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM staff_users WHERE tenant_id IS NULL),
		(SELECT count(*) FROM audit_logs WHERE action = 'platform_admin_created' AND actor_type = 'system')`).Scan(&n, &audited); err != nil {
		t.Fatal(err)
	}
	if n != 1 || audited != 1 {
		t.Fatalf("%d accounts, %d audit rows", n, audited)
	}
}
