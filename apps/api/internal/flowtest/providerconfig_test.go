package flowtest

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/eventstest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

const (
	secretToken = "EAAG-super-secret-token-0123456789"
	secretApp   = "app-secret-value-abcdef"
	secretNext  = "EAAG-rotated-token-ZZZZ9876543210"
	secretKey   = "fake-payment-secret-not-real"
)

func waCreds(token string) map[string]any {
	return map[string]any{"provider": "whatsapp_cloud", "credentials": map[string]string{
		"phone_number_id": "1234567890", "access_token": token, "app_secret": secretApp}}
}

func putConfig(t *testing.T, e *Env, s Session, kind string, body any) Resp {
	t.Helper()
	return e.Call(t, s, "PUT", "/v1/admin/provider-configs/"+kind, "", body)
}

func setDefaultTenant(t *testing.T, e *Env, tn testutil.Tenant) {
	t.Helper()
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE tenants SET is_platform_default = (id = $1)`, tn.ID); err != nil {
		t.Fatal(err)
	}
}

// noSecrets fails when any of the values shows up in text (an answer, a log, an audit row).
func noSecrets(t *testing.T, what, text string, secrets ...string) {
	t.Helper()
	for _, s := range secrets {
		if strings.Contains(text, s) {
			t.Fatalf("%s contains a secret: %q", what, s)
		}
	}
}

func allSecrets() []string { return []string{secretToken, secretApp, secretNext, secretKey} }

func TestProviderConfigSetRotateRevokeOverHTTP(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")

	r := putConfig(t, e, owner, "whatsapp", waCreds(secretToken))
	if r.Status != 200 || r.Str("provider") != "whatsapp_cloud" || r.Str("status") != "active" || r.Int("version") != 1 {
		t.Fatalf("set: %d %v", r.Status, r.Body)
	}
	if r.Str("hint") != "****"+secretToken[len(secretToken)-4:] {
		t.Fatalf("hint = %q", r.Str("hint"))
	}
	for _, k := range []string{"credentials", "access_token", "app_secret", "ciphertext", "key_id"} {
		if _, has := r.Body[k]; has {
			t.Fatalf("answer has field %q", k)
		}
	}
	first := r.Str("rotated_at")

	// Rotate: same slot, new value, version up.
	e.Clock.Advance(time.Hour)
	r = putConfig(t, e, owner, "whatsapp", waCreds(secretNext))
	if r.Status != 200 || r.Int("version") != 2 || r.Str("rotated_at") == first {
		t.Fatalf("rotate: %d %v", r.Status, r.Body)
	}

	l := e.Call(t, owner, "GET", "/v1/admin/provider-configs", "", nil)
	items, _ := l.Body["items"].([]any)
	if l.Status != 200 || len(items) != 1 {
		t.Fatalf("list: %d %v", l.Status, l.Body)
	}
	raw, _ := json.Marshal(l.Body)
	noSecrets(t, "list answer", string(raw), allSecrets()...)

	// Revoke destroys the credentials but keeps the slot.
	d := e.Call(t, owner, "DELETE", "/v1/admin/provider-configs/whatsapp", "", nil)
	if d.Status != 200 || d.Str("status") != "revoked" || d.Str("hint") != "" {
		t.Fatalf("revoke: %d %v", d.Status, d.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM provider_configs WHERE tenant_id = $1 AND status = 'revoked' AND ciphertext IS NULL AND wrapped_dek IS NULL AND key_id IS NULL`, e.A.ID); n != 1 {
		t.Fatalf("revoked rows with the secret destroyed = %d", n)
	}
	if d := e.Call(t, owner, "DELETE", "/v1/admin/provider-configs/whatsapp", "", nil); d.Status != 404 {
		t.Fatalf("second revoke = %d, want 404", d.Status)
	}
	// A revoked slot can be set again.
	if r := putConfig(t, e, owner, "whatsapp", waCreds(secretToken)); r.Status != 200 || r.Str("status") != "active" || r.Int("version") != 4 {
		t.Fatalf("set after revoke: %d %v", r.Status, r.Body)
	}
}

func TestProviderConfigRolesAndAuth(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	counterStaff := e.Staff(t, e.A, "counter@a.test", "counter_staff")
	accountant := e.Staff(t, e.A, "acct@a.test", "accountant")
	cust := e.Customer(t, e.A, "9000000001")

	if r := e.CallTenant(t, e.A, "", "PUT", "/v1/admin/provider-configs/whatsapp", "", waCreds(secretToken)); r.Status != 401 {
		t.Fatalf("anonymous = %d", r.Status)
	}
	for name, s := range map[string]Session{"counter staff": counterStaff, "accountant": accountant, "customer": cust} {
		for _, m := range []string{"GET", "PUT", "DELETE"} {
			path := "/v1/admin/provider-configs"
			if m != "GET" {
				path += "/whatsapp"
			}
			if r := e.Call(t, s, m, path, "", waCreds(secretToken)); r.Status != 403 {
				t.Fatalf("%s %s %s = %d, want 403", name, m, path, r.Status)
			}
		}
	}
	if n := e.Count(t, `SELECT count(*) FROM provider_configs`); n != 0 {
		t.Fatalf("a refused call stored %d rows", n)
	}
	// Owner of tenant B cannot touch tenant A through A's host with B's token.
	ownerB := e.Staff(t, e.B, "owner@b.test", "owner")
	if r := e.CallTenant(t, e.A, ownerB.Token, "GET", "/v1/admin/provider-configs", "", nil); r.Status != 401 && r.Status != 403 {
		t.Fatalf("other tenant's owner = %d", r.Status)
	}
	_ = owner
}

func TestProviderConfigRejectsBadInputWithoutEchoingIt(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	cases := map[string]struct {
		kind string
		body any
		want int
	}{
		"unknown kind":             {"coffee", waCreds(secretToken), 404},
		"unknown provider":         {"whatsapp", map[string]any{"provider": "carrier_pigeon", "credentials": map[string]string{"x": secretToken}}, 400},
		"provider of another kind": {"payment", waCreds(secretToken), 400},
		"missing field":            {"whatsapp", map[string]any{"provider": "whatsapp_cloud", "credentials": map[string]string{"access_token": secretToken}}, 400},
		"extra field": {"whatsapp", map[string]any{"provider": "whatsapp_cloud", "credentials": map[string]string{
			"phone_number_id": "1", "access_token": secretToken, "app_secret": secretApp, "surprise": secretKey}}, 400},
		"empty body": {"whatsapp", map[string]any{}, 400},
	}
	for name, c := range cases {
		r := putConfig(t, e, owner, c.kind, c.body)
		if r.Status != c.want {
			t.Errorf("%s: status %d, want %d (%v)", name, r.Status, c.want, r.Body)
		}
		raw, _ := json.Marshal(r.Body)
		noSecrets(t, name+" answer", string(raw), allSecrets()...)
	}
	noSecrets(t, "log", e.ConfigLog.String(), allSecrets()...)
	if n := e.Count(t, `SELECT count(*) FROM provider_configs`); n != 0 {
		t.Fatalf("bad input stored %d rows", n)
	}
}

func TestProviderConfigIsEncryptedAndAudited(t *testing.T) {
	e := New(t)
	owner := e.Staff(t, e.A, "owner@a.test", "owner")
	putConfig(t, e, owner, "whatsapp", waCreds(secretToken))
	putConfig(t, e, owner, "whatsapp", waCreds(secretNext))
	e.Call(t, owner, "DELETE", "/v1/admin/provider-configs/whatsapp", "", nil)

	// Nothing in the table, in any column, holds a secret in the clear.
	var dump string
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT coalesce(string_agg(t::text, ' '), '') FROM provider_configs t`).Scan(&dump); err != nil {
		t.Fatal(err)
	}
	noSecrets(t, "provider_configs", dump, allSecrets()...)

	// The audit trail names what happened and to which slot, never the credentials.
	rows, err := e.DB.Admin.Query(context.Background(), `SELECT action, detail::text FROM audit_logs WHERE entity = 'provider_config' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var actions []string
	for rows.Next() {
		var a, d string
		if err := rows.Scan(&a, &d); err != nil {
			t.Fatal(err)
		}
		actions = append(actions, a)
		noSecrets(t, "audit row", d, allSecrets()...)
	}
	if strings.Join(actions, ",") != "provider_config.set,provider_config.set,provider_config.revoke" {
		t.Fatalf("audit actions = %v", actions)
	}
	noSecrets(t, "log", e.ConfigLog.String(), allSecrets()...)
	// No event of the outbox holds one either.
	eventstest.AssertNoSecrets(t, e.DB.Admin, allSecrets()...)
}

func TestProviderConfigRowLevelSecurity(t *testing.T) {
	e := New(t)
	ownerA := e.Staff(t, e.A, "owner@a.test", "owner")
	ownerB := e.Staff(t, e.B, "owner@b.test", "owner")
	putConfig(t, e, ownerA, "whatsapp", waCreds(secretToken))

	// B sees nothing of A, through the API and through a raw query on the application role.
	if l := e.Call(t, ownerB, "GET", "/v1/admin/provider-configs", "", nil); len(l.Body["items"].([]any)) != 0 {
		t.Fatalf("tenant B lists %v", l.Body)
	}
	count := func(ctx context.Context, tenant bool) int {
		var n int
		fn := func(ctx context.Context, tx pgx.Tx) error {
			return tx.QueryRow(ctx, `SELECT count(*) FROM provider_configs`).Scan(&n)
		}
		var err error
		if tenant {
			err = e.DB.App.WithTenantTx(ctx, fn)
		} else {
			err = e.DB.App.WithTx(ctx, fn)
		}
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	if n := count(e.Ctx(e.B), true); n != 0 {
		t.Fatalf("B sees %d of A's rows", n)
	}
	if n := count(context.Background(), false); n != 0 {
		t.Fatalf("no tenant sees %d rows", n)
	}
	if n := count(e.Ctx(e.A), true); n != 1 {
		t.Fatalf("A sees %d of its rows", n)
	}
	// B cannot write a row for A, and cannot revoke A's slot.
	err := e.DB.App.WithTenantTx(e.Ctx(e.B), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tx.Exec(ctx, `INSERT INTO provider_configs (tenant_id, kind, provider, key_id, wrapped_dek, ciphertext) VALUES ($1, 'email', 'smtp', 'k', '\x00', '\x00')`, e.A.ID)
		return err
	})
	if err == nil {
		t.Fatal("tenant B inserted a row for tenant A")
	}
	if _, err := e.ProviderConfigs.Revoke(e.Ctx(e.B), tenantconfig.Actor{}, tenantconfig.KindWhatsApp); !errors.Is(err, tenantconfig.ErrNotFound) {
		t.Fatalf("B revokes A's slot: %v", err)
	}
	if n := e.Count(t, `SELECT count(*) FROM provider_configs WHERE tenant_id = $1 AND status = 'active'`, e.A.ID); n != 1 {
		t.Fatal("A's slot was changed by B")
	}
}

func TestResolveOwnConfigWins(t *testing.T) {
	e := New(t)
	ownerA := e.Staff(t, e.A, "owner@a.test", "owner")
	ownerB := e.Staff(t, e.B, "owner@b.test", "owner")
	setDefaultTenant(t, e, e.B)
	putConfig(t, e, ownerB, "whatsapp", map[string]any{"provider": "whatsapp_gateway", "credentials": map[string]string{"base_url": "https://gw.example", "token": "default-gateway-token-1234"}})
	putConfig(t, e, ownerA, "whatsapp", waCreds(secretToken))

	r, err := e.ProviderConfigs.Resolve(e.Ctx(e.A), tenantconfig.KindWhatsApp)
	if err != nil {
		t.Fatal(err)
	}
	if r.Provider != "whatsapp_cloud" || r.Fallback || r.SourceTenantID != e.A.ID || r.Creds["access_token"] != secretToken {
		t.Fatalf("resolved %+v", r)
	}
}

func TestMessagingFallsBackToDefaultTenantButPaymentAndERPDoNot(t *testing.T) {
	e := New(t)
	ownerB := e.Staff(t, e.B, "owner@b.test", "owner") // B is the platform default tenant
	setDefaultTenant(t, e, e.B)
	for kind, body := range map[string]map[string]any{
		"whatsapp": {"provider": "whatsapp_gateway", "credentials": map[string]string{"base_url": "https://gw.example", "token": "default-gateway-token-1234"}},
		"email":    {"provider": "smtp", "credentials": map[string]string{"host": "smtp.example", "from": "Shop <a@example.com>", "password": "smtp-password-0001"}},
		"payment":  {"provider": "razorpay", "credentials": map[string]string{"key_id": "rzp_live_1234567890", "key_secret": secretKey}},
		"erp":      {"provider": "jwelly", "credentials": map[string]string{"base_url": "https://erp.example", "api_key": "fake-erp-key-not-real"}},
	} {
		if r := putConfig(t, e, ownerB, kind, body); r.Status != 200 {
			t.Fatalf("seed %s: %d %v", kind, r.Status, r.Body)
		}
	}
	// Tenant A has no configuration of its own.
	for _, kind := range []tenantconfig.Kind{tenantconfig.KindWhatsApp, tenantconfig.KindEmail} {
		r, err := e.ProviderConfigs.Resolve(e.Ctx(e.A), kind)
		if err != nil || !r.Fallback || r.SourceTenantID != e.B.ID {
			t.Fatalf("%s: %+v, %v (want the default tenant's configuration)", kind, r, err)
		}
	}
	for _, kind := range []tenantconfig.Kind{tenantconfig.KindPayment, tenantconfig.KindERP, tenantconfig.KindSMS} {
		_, err := e.ProviderConfigs.Resolve(e.Ctx(e.A), kind)
		var nc *tenantconfig.NotConfiguredError
		if !errors.Is(err, tenantconfig.ErrNotConfigured) || !errors.As(err, &nc) || nc.Kind != kind {
			t.Fatalf("%s: %v, want a NotConfiguredError for the kind", kind, err)
		}
	}
	// The fallback copies nothing: A has no rows of its own.
	if n := e.Count(t, `SELECT count(*) FROM provider_configs WHERE tenant_id = $1`, e.A.ID); n != 0 {
		t.Fatalf("the fallback stored %d rows for tenant A", n)
	}
	// The default tenant itself with a missing slot gets the plain error, no loop.
	if _, err := e.ProviderConfigs.Resolve(e.Ctx(e.B), tenantconfig.KindSMS); !errors.Is(err, tenantconfig.ErrNotConfigured) {
		t.Fatalf("default tenant, no sms: %v", err)
	}
}

func TestNoDefaultTenantMeansNoFallback(t *testing.T) {
	e := New(t)
	ownerB := e.Staff(t, e.B, "owner@b.test", "owner")
	putConfig(t, e, ownerB, "whatsapp", waCreds(secretToken)) // B is not flagged
	if _, err := e.ProviderConfigs.Resolve(e.Ctx(e.A), tenantconfig.KindWhatsApp); !errors.Is(err, tenantconfig.ErrNotConfigured) {
		t.Fatalf("with no default tenant: %v", err)
	}
}

func TestRevokedConfigFallsBackForMessagingOnly(t *testing.T) {
	e := New(t)
	ownerA := e.Staff(t, e.A, "owner@a.test", "owner")
	ownerB := e.Staff(t, e.B, "owner@b.test", "owner")
	setDefaultTenant(t, e, e.B)
	putConfig(t, e, ownerB, "whatsapp", map[string]any{"provider": "whatsapp_gateway", "credentials": map[string]string{"base_url": "https://gw.example", "token": "default-gateway-token-1234"}})
	pay := map[string]any{"provider": "razorpay", "credentials": map[string]string{"key_id": "rzp_live_1234567890", "key_secret": secretKey}}
	putConfig(t, e, ownerA, "whatsapp", waCreds(secretToken))
	putConfig(t, e, ownerA, "payment", pay)
	if _, err := e.ProviderConfigs.Resolve(e.Ctx(e.A), tenantconfig.KindPayment); err != nil {
		t.Fatalf("payment with its own config: %v", err)
	}
	e.Call(t, ownerA, "DELETE", "/v1/admin/provider-configs/whatsapp", "", nil)
	e.Call(t, ownerA, "DELETE", "/v1/admin/provider-configs/payment", "", nil)
	if r, err := e.ProviderConfigs.Resolve(e.Ctx(e.A), tenantconfig.KindWhatsApp); err != nil || !r.Fallback {
		t.Fatalf("revoked whatsapp: %+v %v", r, err)
	}
	if _, err := e.ProviderConfigs.Resolve(e.Ctx(e.A), tenantconfig.KindPayment); !errors.Is(err, tenantconfig.ErrNotConfigured) {
		t.Fatalf("revoked payment: %v", err)
	}
}

func TestResolveNeedsATenant(t *testing.T) {
	e := New(t)
	if _, err := e.ProviderConfigs.Resolve(context.Background(), tenantconfig.KindWhatsApp); !errors.Is(err, db.ErrNoTenant) {
		t.Fatalf("no tenant: %v", err)
	}
}

func TestPlatformDefaultTenantIsUniqueAndFound(t *testing.T) {
	e := New(t)
	store := tenancy.PGStore{Pool: e.DB.App}
	if id, err := store.PlatformDefaultTenantID(context.Background()); err != nil || id != 0 {
		t.Fatalf("none flagged: %d %v", id, err)
	}
	setDefaultTenant(t, e, e.A)
	if id, err := store.PlatformDefaultTenantID(context.Background()); err != nil || id != e.A.ID {
		t.Fatalf("flagged A: %d %v", id, err)
	}
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE tenants SET is_platform_default = true WHERE id = $1`, e.B.ID); err == nil {
		t.Fatal("two platform default tenants were accepted")
	}
}

func TestKeyRotationRewrapsAndKeepsWorking(t *testing.T) {
	e := New(t)
	ownerA := e.Staff(t, e.A, "owner@a.test", "owner")
	putConfig(t, e, ownerA, "whatsapp", waCreds(secretToken))

	k2 := []byte("k2-master-key-for-tests-32bytes!")
	both, err := secretbox.NewKeyring(map[string][]byte{"k1": MasterKey, "k2": k2}, "k2")
	if err != nil {
		t.Fatal(err)
	}
	next := *e.ProviderConfigs
	next.Keys = both
	r, err := next.Resolve(e.Ctx(e.A), tenantconfig.KindWhatsApp)
	if err != nil || r.Creds["access_token"] != secretToken {
		t.Fatalf("resolve with both keys: %+v %v", r, err)
	}
	var keyID string
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT key_id FROM provider_configs WHERE tenant_id = $1`, e.A.ID).Scan(&keyID); err != nil || keyID != "k2" {
		t.Fatalf("after the first use the data key is wrapped by %q (%v), want k2", keyID, err)
	}
	// The old master key can be retired now.
	only, _ := secretbox.NewKeyring(map[string][]byte{"k2": k2}, "k2")
	next.Keys = only
	if r, err := next.Resolve(e.Ctx(e.A), tenantconfig.KindWhatsApp); err != nil || r.Creds["access_token"] != secretToken {
		t.Fatalf("resolve with the new key only: %v", err)
	}
	// New values seal under the active key.
	if _, err := next.Set(e.Ctx(e.A), tenantconfig.Actor{}, tenantconfig.KindEmail, "smtp", tenantconfig.Creds{"host": "h", "from": "A <a@example.com>"}); err != nil {
		t.Fatal(err)
	}
	if n := e.Count(t, `SELECT count(*) FROM provider_configs WHERE key_id <> 'k2'`); n != 0 {
		t.Fatalf("%d rows still name the retired key", n)
	}
}

func TestWrongMasterKeyFailsWithoutLeaking(t *testing.T) {
	e := New(t)
	ownerA := e.Staff(t, e.A, "owner@a.test", "owner")
	putConfig(t, e, ownerA, "whatsapp", waCreds(secretToken))
	wrong, _ := secretbox.NewKeyring(map[string][]byte{"k1": []byte("some-other-master-key-32-bytes!!")}, "k1")
	bad := *e.ProviderConfigs
	bad.Keys = wrong
	_, err := bad.Resolve(e.Ctx(e.A), tenantconfig.KindWhatsApp)
	if !errors.Is(err, secretbox.ErrOpen) {
		t.Fatalf("wrong key: %v, want secretbox.ErrOpen", err)
	}
	noSecrets(t, "error", err.Error(), allSecrets()...)
	unknown, _ := secretbox.NewKeyring(map[string][]byte{"other": []byte("some-other-master-key-32-bytes!!")}, "other")
	bad.Keys = unknown
	if _, err := bad.Resolve(e.Ctx(e.A), tenantconfig.KindWhatsApp); !errors.Is(err, secretbox.ErrUnknownKey) {
		t.Fatalf("unknown key id: %v", err)
	}
}

func TestSealedCredentialsDoNotOpenInAnotherSlot(t *testing.T) {
	e := New(t)
	ownerA := e.Staff(t, e.A, "owner@a.test", "owner")
	ownerB := e.Staff(t, e.B, "owner@b.test", "owner")
	putConfig(t, e, ownerA, "whatsapp", waCreds(secretToken))
	putConfig(t, e, ownerB, "whatsapp", waCreds(secretNext))
	// An attacker with database write access copies A's sealed bytes onto B's row.
	if _, err := e.DB.Admin.Exec(context.Background(), `
		UPDATE provider_configs b SET key_id = a.key_id, wrapped_dek = a.wrapped_dek, ciphertext = a.ciphertext
		FROM provider_configs a WHERE a.tenant_id = $1 AND b.tenant_id = $2`, e.A.ID, e.B.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.ProviderConfigs.Resolve(e.Ctx(e.B), tenantconfig.KindWhatsApp); !errors.Is(err, secretbox.ErrOpen) {
		t.Fatalf("copied credentials opened for another tenant: %v", err)
	}
}

func TestProviderConfigRowConstraints(t *testing.T) {
	e := New(t)
	exec := func(q string, args ...any) error {
		_, err := e.DB.Admin.Exec(context.Background(), q, args...)
		return err
	}
	// An active slot must carry sealed bytes; a revoked one must carry none.
	if exec(`INSERT INTO provider_configs (tenant_id, kind, provider) VALUES ($1, 'email', 'smtp')`, e.A.ID) == nil {
		t.Fatal("active slot without credentials was accepted")
	}
	if exec(`INSERT INTO provider_configs (tenant_id, kind, provider, status, key_id, wrapped_dek, ciphertext, revoked_at)
		VALUES ($1, 'email', 'smtp', 'revoked', 'k1', '\x00', '\x00', now())`, e.A.ID) == nil {
		t.Fatal("revoked slot that still holds credentials was accepted")
	}
	if exec(`INSERT INTO provider_configs (tenant_id, kind, provider, key_id, wrapped_dek, ciphertext) VALUES ($1, 'telegram', 'x', 'k', '\x00', '\x00')`, e.A.ID) == nil {
		t.Fatal("unknown kind was accepted")
	}
	ok := `INSERT INTO provider_configs (tenant_id, kind, provider, key_id, wrapped_dek, ciphertext) VALUES ($1, 'email', 'smtp', 'k', '\x00', '\x00')`
	if err := exec(ok, e.A.ID); err != nil {
		t.Fatal(err)
	}
	if exec(ok, e.A.ID) == nil {
		t.Fatal("two slots of one kind for one tenant were accepted")
	}
}
