package flowtest_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
)

// A platform user acting for the shop may reverse as its owner does, and the audit row says who it was.
func TestReversalByAnActingPlatformUserNamesThem(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	reverify(t, e, god)
	token, _ := impersonate(t, e, god, e.A)

	staff, cust := e.Staff(t, e.A, "s@a.test", "owner"), e.Customer(t, e.A, "9876500914")
	e.Fund(t, staff, cust, "gold", 600_000)
	var txn string
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT uuid::text FROM transactions`).Scan(&txn); err != nil {
		t.Fatal(err)
	}
	r := e.CallTenant(t, e.A, token, http.MethodPost, "/v1/admin/transactions/"+txn+"/reverse", flowtest.Key("r"), map[string]any{"reason": "shop asked"})
	if r.Status != 201 {
		t.Fatalf("reverse: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'ledger.reversed' AND actor_type = 'god_impersonation'
		AND actor_id = $1 AND impersonated_tenant_id = $2`, god.id, e.A.ID); n != 1 {
		t.Fatalf("%d audit rows name the platform user", n)
	}
}
