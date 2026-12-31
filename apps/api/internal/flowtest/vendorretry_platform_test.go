package flowtest_test

import (
	"net/http"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
)

// A platform user acting for the shop may send a failed order again as its owner does, and the audit row says who it was.
func TestVendorOrderRetryByAnActingPlatformUserNamesThem(t *testing.T) {
	e, path := flowtest.FailedVendorOrder(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	reverify(t, e, god)
	token, _ := impersonate(t, e, god, e.A)

	r := e.CallTenant(t, e.A, token, http.MethodPost, path, flowtest.Key("retry"), nil)
	if r.Status != http.StatusOK || r.Str("status") != "pending" {
		t.Fatalf("retry: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'vendor_order_retried' AND actor_type = 'god_impersonation'
		AND actor_id = $1 AND impersonated_tenant_id = $2`, god.id, e.A.ID); n != 1 {
		t.Fatalf("%d audit rows name the platform user", n)
	}
}
