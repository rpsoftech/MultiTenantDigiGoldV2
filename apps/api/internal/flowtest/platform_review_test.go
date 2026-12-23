package flowtest_test

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
)

// A shop adding staff and the platform adding an account for the same address must not both succeed: the unique
// indexes cannot see each other (a platform row has no tenant).
func TestOneEmailIsNeverMadeOnBothSidesAtOnce(t *testing.T) {
	e := flowtest.New(t)
	hash, err := auth.HashPassword(flowtest.Password)
	if err != nil {
		t.Fatal(err)
	}
	const email = "both@platform.test"
	inserted, release := make(chan struct{}), make(chan struct{})
	shop, platform := make(chan error, 1), make(chan error, 1)
	go func() {
		ctx := db.WithTenantID(context.Background(), e.A.ID)
		shop <- e.DB.App.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			_, err := auth.CreateStaff(ctx, tx, email, auth.RoleCounterStaff, hash)
			close(inserted)
			<-release
			return err
		})
	}()
	<-inserted
	go func() {
		_, err := e.Auth.CreatePlatformAccount(context.Background(), nil, email, auth.PlatformGod, flowtest.Password, auth.Meta{})
		platform <- err
	}()
	select {
	case err := <-platform:
		close(release)
		t.Fatalf("the platform account did not wait for the shop's open transaction: %v", err)
	case <-time.After(2 * time.Second):
	}
	close(release)
	if err := <-shop; err != nil {
		t.Fatal(err)
	}
	if err := <-platform; !errors.Is(err, auth.ErrShopAccount) {
		t.Fatalf("platform account after the shop's: %v", err)
	}
}

// Addresses are stored in lower case today, but a row that is not must still be found.
func TestShopEmailInAnyCaseIsNoPlatformAccount(t *testing.T) {
	e := flowtest.New(t)
	if _, err := e.DB.Admin.Exec(context.Background(),
		`INSERT INTO staff_users (tenant_id, email, password_hash, role) VALUES ($1, 'Mixed@Shop.Test', 'x', 'owner')`, e.A.ID); err != nil {
		t.Fatal(err)
	}
	_, err := e.Auth.CreatePlatformAccount(context.Background(), nil, "mixed@shop.test", auth.PlatformGod, flowtest.Password, auth.Meta{})
	if !errors.Is(err, auth.ErrShopAccount) {
		t.Fatalf("got %v", err)
	}
}

// A plan that cannot be set leaves no tenant behind, so a retry still applies it.
func TestOnboardingWithAPlanIsAllOrNothing(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	exec := func(sql string) {
		t.Helper()
		if _, err := e.DB.Admin.Exec(context.Background(), sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`CREATE FUNCTION no_plan() RETURNS trigger LANGUAGE plpgsql AS 'BEGIN RAISE EXCEPTION ''plan refused''; END'`)
	exec(`CREATE TRIGGER no_plan BEFORE UPDATE OF billing_model ON tenants FOR EACH ROW EXECUTE FUNCTION no_plan()`)
	body := map[string]any{"name": "Shop C", "domain": "c.test", "owner_email": "owner@c.test", "owner_password": flowtest.Password, "plan": "per_transaction"}
	if r := pcall(t, e, god.token, http.MethodPost, "/tenants", body); r.Status != 500 {
		t.Fatalf("onboard with a failing plan: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM tenants WHERE name = 'Shop C'`); n != 0 {
		t.Fatalf("%d tenants left behind", n)
	}
	exec(`DROP TRIGGER no_plan ON tenants`)
	if r := pcall(t, e, god.token, http.MethodPost, "/tenants", body); r.Status != 201 || r.Str("plan") != "per_transaction" {
		t.Fatalf("retry: %d %v", r.Status, r.Body)
	}
}

func TestPlatformListsArePaged(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	newAccount(t, e, "two@platform.test", auth.PlatformSupport)
	newAccount(t, e, "three@platform.test", auth.PlatformSupport)
	for _, list := range []struct {
		path string
		all  int
	}{{"/admins", 3}, {"/tenants", 2}} {
		seen := map[string]bool{}
		after, pages := "", 0
		for {
			r := pcall(t, e, god.token, http.MethodGet, list.path+"?limit=1&after="+after, nil)
			items, _ := r.Body["items"].([]any)
			if r.Status != 200 || len(items) != 1 {
				t.Fatalf("%s page: %d %v", list.path, r.Status, r.Body)
			}
			seen[items[0].(map[string]any)["uuid"].(string)] = true
			pages++
			after = r.Str("next")
			if after == "" || pages > list.all {
				break
			}
		}
		if len(seen) != list.all || pages != list.all {
			t.Fatalf("%s: %d accounts in %d pages, want %d", list.path, len(seen), pages, list.all)
		}
		for _, bad := range []string{"limit=0", "limit=x", "after=nope"} {
			if r := pcall(t, e, god.token, http.MethodGet, list.path+"?"+bad, nil); r.Status != 400 {
				t.Fatalf("%s?%s: %d %v", list.path, bad, r.Status, r.Body)
			}
		}
	}
}

func TestEndingAnImpersonationThatIsNotYoursIsNotFound(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	other := signUp(t, e, "other@platform.test", auth.PlatformGod)
	token, id := impersonate(t, e, god, e.A)
	for who, path := range map[string]string{other.token: "/impersonations/" + id, god.token: "/impersonations/0198f000-0000-7000-8000-000000000000"} {
		if r := pcall(t, e, who, http.MethodDelete, path, nil); r.Status != 404 {
			t.Fatalf("end %s: %d %v", path, r.Status, r.Body)
		}
	}
	if r := e.CallTenant(t, e.A, token, http.MethodGet, "/v1/auth/me", "", nil); r.Status != 200 {
		t.Fatalf("still running: %d %v", r.Status, r.Body)
	}
	// Ending your own twice is the same answer twice.
	for i := range 2 {
		if r := pcall(t, e, god.token, http.MethodDelete, "/impersonations/"+id, nil); r.Status != 204 {
			t.Fatalf("own end %d: %d %v", i, r.Status, r.Body)
		}
	}
}

// The owner's staff screen is a second way to make shop staff; it must keep the same rule.
func TestOwnerCannotAddAPlatformAccountAsStaff(t *testing.T) {
	e := flowtest.New(t)
	signUp(t, e, "boss@platform.test", auth.PlatformGod)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	r := e.Call(t, owner, http.MethodPost, "/v1/admin/staff", "", map[string]any{"email": "Boss@Platform.Test", "role": "accountant", "password": flowtest.Password})
	if r.Status != 409 || r.ErrCode() != "email_taken" {
		t.Fatalf("add: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM staff_users WHERE email = 'boss@platform.test' AND tenant_id IS NOT NULL`); n != 0 {
		t.Fatalf("%d shop accounts", n)
	}
}

// Staff accounts are changed by an owner of the shop in person, not by someone acting as one.
func TestImpersonationCannotChangeStaffAccounts(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	token, _ := impersonate(t, e, god, e.A)
	r := e.CallTenant(t, e.A, token, http.MethodPost, "/v1/admin/staff", "", map[string]any{"email": "new@a.test", "role": "owner", "password": flowtest.Password})
	if r.Status != 403 {
		t.Fatalf("add: %d %v", r.Status, r.Body)
	}
}
