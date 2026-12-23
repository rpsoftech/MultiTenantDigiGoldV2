package wiring

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/eventstest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

const ownerPassword = "a-long-owner-password"

var newShop = NewTenant{Name: "Shree Jewellers", Domain: "Shop.Example.com", OwnerEmail: " Owner@Example.com "}

func givePassword(p string) func() (string, error) {
	return func() (string, error) { return p, nil }
}

// noPassword fails the test when the command asks for a password it must not need.
func noPassword(t *testing.T) func() (string, error) {
	return func() (string, error) {
		t.Helper()
		t.Error("asked for a password although nothing is to be created")
		return "", errors.New("unexpected")
	}
}

func count(t *testing.T, d *testutil.DB, query string, args ...any) int {
	t.Helper()
	var n int
	if err := d.Admin.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// rowCounts is every table the command writes to.
func rowCounts(t *testing.T, d *testutil.DB) [4]int {
	t.Helper()
	var out [4]int
	for i, table := range []string{"tenants", "tenant_domains", "staff_users", "audit_logs"} {
		out[i] = count(t, d, "SELECT count(*) FROM "+table)
	}
	return out
}

func ownerHash(t *testing.T, d *testutil.DB) string {
	t.Helper()
	var h string
	if err := d.Admin.QueryRow(context.Background(),
		"SELECT password_hash FROM staff_users WHERE email = 'owner@example.com'").Scan(&h); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestCreateTenant(t *testing.T) {
	d := testutil.NewDB(t)
	out, err := CreateTenant(context.Background(), d.App, newShop, givePassword(ownerPassword))
	if err != nil {
		t.Fatal(err)
	}
	if out.Existed || !out.OwnerActive || out.Domain != "shop.example.com" || out.OwnerEmail != "owner@example.com" || out.TenantUUID == "" {
		t.Fatalf("out = %+v", out)
	}
	if got := rowCounts(t, d); got != [4]int{1, 1, 1, 1} {
		t.Fatalf("rows = %v", got)
	}
	if n := count(t, d, `SELECT count(*) FROM tenants t
		JOIN tenant_domains td ON td.tenant_id = t.id AND td.is_primary AND td.domain = 'shop.example.com'
		JOIN staff_users s ON s.tenant_id = t.id AND s.role = 'owner' AND s.active AND s.platform_role IS NULL
		JOIN audit_logs a ON a.tenant_id = t.id AND a.action = 'tenant_created' AND a.actor_type = 'system'
			AND a.entity = 'tenant' AND a.entity_id = t.id AND a.detail->>'owner_uuid' = s.uuid::text
		WHERE t.uuid = $1 AND t.name = 'Shree Jewellers' AND t.status = 'active'`, out.TenantUUID); n != 1 {
		t.Fatalf("tenant, domain, owner and audit row do not match: %d", n)
	}
	if h := ownerHash(t, d); !auth.VerifyPassword(ownerPassword, h) || strings.Contains(h, ownerPassword) {
		t.Fatal("password is not stored as a hash of what was given")
	}
	if n := count(t, d, "SELECT count(*) FROM audit_logs WHERE detail::text LIKE '%' || $1 || '%'", ownerPassword); n != 0 {
		t.Fatal("password in the audit trail")
	}
}

func TestCreateTenantAgainChangesNothing(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	first, err := CreateTenant(ctx, d.App, newShop, givePassword(ownerPassword))
	if err != nil {
		t.Fatal(err)
	}
	rows, hash := rowCounts(t, d), ownerHash(t, d)

	again, err := CreateTenant(ctx, d.App, newShop, noPassword(t))
	if err != nil {
		t.Fatal(err)
	}
	if !again.Existed || !again.OwnerActive || again.TenantUUID != first.TenantUUID {
		t.Fatalf("again = %+v", again)
	}
	if rowCounts(t, d) != rows || ownerHash(t, d) != hash {
		t.Fatal("a repeat run wrote something")
	}

	if _, err := d.Admin.Exec(ctx, "UPDATE staff_users SET active = false"); err != nil {
		t.Fatal(err)
	}
	off, err := CreateTenant(ctx, d.App, newShop, noPassword(t))
	if err != nil || !off.Existed || off.OwnerActive {
		t.Fatalf("inactive owner: %+v, %v", off, err)
	}
}

func TestCreateTenantRefusesATakenDomain(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	if _, err := CreateTenant(ctx, d.App, newShop, givePassword(ownerPassword)); err != nil {
		t.Fatal(err)
	}
	// A staff member who is not an owner does not make the run a repeat either.
	if _, err := d.Admin.Exec(ctx, `INSERT INTO staff_users (tenant_id, email, role, password_hash)
		SELECT id, 'counter@example.com', 'counter_staff', 'x' FROM tenants`); err != nil {
		t.Fatal(err)
	}
	rows, hash := rowCounts(t, d), ownerHash(t, d)
	for name, in := range map[string]NewTenant{
		"other name":     {Name: "Another Shop", Domain: "shop.example.com", OwnerEmail: "owner@example.com"},
		"other owner":    {Name: "Shree Jewellers", Domain: "shop.example.com", OwnerEmail: "thief@example.com"},
		"not an owner":   {Name: "Shree Jewellers", Domain: "shop.example.com", OwnerEmail: "counter@example.com"},
		"same after use": {Name: "Another Shop", Domain: "SHOP.example.com.:443", OwnerEmail: "new@example.com"},
	} {
		if _, err := CreateTenant(ctx, d.App, in, noPassword(t)); !errors.Is(err, ErrDomainTaken) {
			t.Errorf("%s: err = %v, want ErrDomainTaken", name, err)
		}
	}
	if rowCounts(t, d) != rows || ownerHash(t, d) != hash {
		t.Fatal("a refused run wrote something")
	}
}

func TestCreateTenantBadInput(t *testing.T) {
	d := testutil.NewDB(t)
	ok := NewTenant{Name: "Shop", Domain: "shop.example.com", OwnerEmail: "owner@example.com"}
	with := func(f func(*NewTenant)) NewTenant { in := ok; f(&in); return in }
	for name, c := range map[string]struct {
		in   NewTenant
		pass string
		want error
	}{
		"empty name":     {with(func(n *NewTenant) { n.Name = "  " }), ownerPassword, ErrInvalidTenantName},
		"long name":      {with(func(n *NewTenant) { n.Name = strings.Repeat("a", 101) }), ownerPassword, ErrInvalidTenantName},
		"control name":   {with(func(n *NewTenant) { n.Name = "Shop\x1b[2J" }), ownerPassword, ErrInvalidTenantName},
		"url as domain":  {with(func(n *NewTenant) { n.Domain = "https://shop.example.com" }), ownerPassword, tenancy.ErrInvalidDomain},
		"one label":      {with(func(n *NewTenant) { n.Domain = "shop" }), ownerPassword, tenancy.ErrInvalidDomain},
		"no email":       {with(func(n *NewTenant) { n.OwnerEmail = "owner" }), ownerPassword, auth.ErrInvalidEmail},
		"display name":   {with(func(n *NewTenant) { n.OwnerEmail = "Owner <owner@example.com>" }), ownerPassword, auth.ErrInvalidEmail},
		"short password": {ok, "short", auth.ErrWeakPassword},
		"no password":    {ok, "", auth.ErrWeakPassword},
	} {
		if _, err := CreateTenant(context.Background(), d.App, c.in, givePassword(c.pass)); !errors.Is(err, c.want) {
			t.Errorf("%s: err = %v, want %v", name, err, c.want)
		}
	}
	if got := rowCounts(t, d); got != [4]int{} {
		t.Fatalf("rows = %v", got)
	}
}

func TestCreateTenantIsOneTransaction(t *testing.T) {
	d := testutil.NewDB(t)
	// The last write fails: none of the earlier ones may stay.
	if _, err := d.Admin.Exec(context.Background(), "REVOKE INSERT ON audit_logs FROM digigold_app"); err != nil {
		t.Fatal(err)
	}
	if _, err := CreateTenant(context.Background(), d.App, newShop, givePassword(ownerPassword)); err == nil {
		t.Fatal("want an error")
	}
	if got := rowCounts(t, d); got != [4]int{} {
		t.Fatalf("rows left behind = %v", got)
	}
}

func TestCreateTenantConcurrentRuns(t *testing.T) {
	d := testutil.NewDB(t)
	const n = 4
	var wg, ready sync.WaitGroup
	ready.Add(n)
	results := make([]CreatedTenant, n)
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Every run passes the first check before any of them writes.
			results[i], errs[i] = CreateTenant(context.Background(), d.App, newShop, func() (string, error) {
				ready.Done()
				ready.Wait()
				return ownerPassword, nil
			})
		}()
	}
	wg.Wait()
	created := 0
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("run %d: %v", i, errs[i])
		}
		if !results[i].Existed {
			created++
		}
		if results[i].TenantUUID != results[0].TenantUUID {
			t.Fatalf("different tenants: %+v", results)
		}
	}
	if got := rowCounts(t, d); created != 1 || got != [4]int{1, 1, 1, 1} {
		t.Fatalf("created = %d, rows = %v", created, got)
	}
}

// signIn posts a staff login to the app as the proxy would, naming the tenant by Host.
func signIn(t *testing.T, d *testutil.DB, cfg auth.Config, host, email, password string) (int, map[string]any) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ev := eventstest.New(t, d.App, d.Admin, &notify.Recorder{})
	svc, err := auth.NewService(d.App, ev.Dispatcher, cfg, log)
	if err != nil {
		t.Fatal(err)
	}
	app, err := server.New(server.Deps{Logger: log, DB: d.App, Auth: svc,
		Resolver: &tenancy.Resolver{Store: tenancy.PGStore{Pool: d.App}, Logger: log}})
	if err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"email": email, "password": password})
	req := httptest.NewRequest(http.MethodPost, "/v1/auth/staff/login", strings.NewReader(string(body)))
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	res, err := app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	out := map[string]any{}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return res.StatusCode, out
}

func TestCreatedOwnerCanSignIn(t *testing.T) {
	d := testutil.NewDB(t)
	if _, err := CreateTenant(context.Background(), d.App, newShop, givePassword(ownerPassword)); err != nil {
		t.Fatal(err)
	}
	secret := []byte(strings.Repeat("s", 32))
	plain := auth.Config{Secret: secret}

	status, body := signIn(t, d, plain, "shop.example.com", "owner@example.com", ownerPassword)
	if status != http.StatusOK || body["access_token"] == "" || body["access_token"] == nil {
		t.Fatalf("login: %d %v", status, body)
	}
	if status, _ := signIn(t, d, plain, "shop.example.com", "owner@example.com", "not-the-password"); status != http.StatusUnauthorized {
		t.Fatalf("wrong password: %d", status)
	}

	// With the second factor required for owners, as on a server with SECRETS_KEYS, the first sign in asks to set it up.
	keys, err := secretbox.ParseKeys("k1:"+strings.Repeat("A", 43)+"=", "")
	if err != nil {
		t.Fatal(err)
	}
	status, body = signIn(t, d, auth.Config{Secret: secret, Keys: keys, TOTPRequiredRoles: []string{auth.RoleOwner}},
		"shop.example.com", "owner@example.com", ownerPassword)
	mfa, _ := body["mfa"].(map[string]any)
	if status != http.StatusOK || mfa["status"] != auth.MFAEnrollmentRequired || mfa["token"] == "" {
		t.Fatalf("login with required second factor: %d %v", status, body)
	}
}

func TestCreateTenantLeavesOtherTenantsAlone(t *testing.T) {
	d := testutil.NewDB(t)
	ctx := context.Background()
	other := d.SeedTenant(t, "Other Shop", "other.example.com", "active")
	h, err := auth.HashPassword("the-other-password")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.Admin.Exec(ctx, `INSERT INTO staff_users (tenant_id, email, role, password_hash)
		VALUES ($1, 'owner@example.com', 'owner', $2)`, other.ID, h); err != nil {
		t.Fatal(err)
	}
	snapshot := func() string {
		var s string
		if err := d.Admin.QueryRow(ctx, `SELECT concat(
			(SELECT row(t.*) FROM tenants t WHERE t.id = $1),
			(SELECT string_agg(row(td.*)::text, ',') FROM tenant_domains td WHERE td.tenant_id = $1),
			(SELECT string_agg(row(s.*)::text, ',') FROM staff_users s WHERE s.tenant_id = $1),
			(SELECT count(*) FROM audit_logs a WHERE a.tenant_id = $1))`, other.ID).Scan(&s); err != nil {
			t.Fatal(err)
		}
		return s
	}
	before := snapshot()

	// The same email signs in to two shops, each with its own password.
	if _, err := CreateTenant(ctx, d.App, newShop, givePassword(ownerPassword)); err != nil {
		t.Fatal(err)
	}
	// The other shop's domain cannot be taken over.
	if _, err := CreateTenant(ctx, d.App, NewTenant{Name: "Shree Jewellers", Domain: "other.example.com", OwnerEmail: "owner@example.com"},
		noPassword(t)); !errors.Is(err, ErrDomainTaken) {
		t.Fatalf("err = %v", err)
	}
	if after := snapshot(); after != before {
		t.Fatalf("other tenant changed:\n%s\n%s", before, after)
	}
	cfg := auth.Config{Secret: []byte(strings.Repeat("s", 32))}
	if status, _ := signIn(t, d, cfg, "other.example.com", "owner@example.com", "the-other-password"); status != http.StatusOK {
		t.Fatalf("other owner: %d", status)
	}
	if status, _ := signIn(t, d, cfg, "other.example.com", "owner@example.com", ownerPassword); status != http.StatusUnauthorized {
		t.Fatalf("new password worked on the other shop: %d", status)
	}
}
