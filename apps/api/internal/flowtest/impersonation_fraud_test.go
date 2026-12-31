package flowtest_test

import (
	"errors"
	"net/http"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/fraud"
)

// The fraud limits stay in force after the session ends, so a platform user acting as a shop reads them and no more.
func TestImpersonationCannotChangeFraudLimits(t *testing.T) {
	e := flowtest.New(t)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	token, _ := impersonate(t, e, god, e.A)
	const path = "/v1/admin/fraud/settings"
	body := map[string]any{"settings": map[string]any{}, "note": "x"}
	saved := func() int { return e.Count(t, `SELECT count(*) FROM fraud_settings`) }

	if r := e.CallTenant(t, e.A, token, http.MethodPut, path, "", body); r.Status != 403 || r.ErrCode() != "forbidden" {
		t.Errorf("PUT while impersonating: %d %v", r.Status, r.Body)
	}
	if r := e.CallTenant(t, e.A, token, http.MethodGet, path, "", nil); r.Status != 200 {
		t.Errorf("GET while impersonating: %d %v", r.Status, r.Body)
	}
	// The service refuses it too, for a caller that does not come through the route.
	ctx := db.WithOperator(e.Ctx(e.A), db.Operator{Kind: db.OperatorImpersonation, ID: 1})
	if _, err := e.Fraud.SaveSettings(ctx, fraud.Actor{}, fraud.Defaults(), "x"); !errors.Is(err, auth.ErrForbidden) {
		t.Errorf("service: %v", err)
	}
	if n := saved(); n != 0 {
		t.Fatalf("%d versions saved by an impersonation", n)
	}
	if r := e.Call(t, owner, http.MethodPut, path, "", body); r.Status != 200 {
		t.Errorf("owner: %d %v", r.Status, r.Body)
	}
}
