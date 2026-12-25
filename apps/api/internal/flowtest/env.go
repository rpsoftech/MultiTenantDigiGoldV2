// Package flowtest is the test harness for the counter credit and withdrawal flows: a migrated database, real
// auth, real pricing on a fake rate source, and the HTTP app. It is imported only by tests.
package flowtest

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/apikeys"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/backup"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/counter"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/eventstest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/fraud"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/invoice"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/kyc"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/media"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pageconfig"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/recon"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sip"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/support"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/vendorbuy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/webhooks"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/wiring"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/withdrawal"
)

// Password is the password of every seeded staff user.
const Password = "correct horse battery"

// Secret keys the code hashes in tests.
var Secret = []byte("0123456789abcdef0123456789abcdef")

// MasterKey is the 32 byte master key "k1" of the credential service in tests.
var MasterKey = []byte("k1-master-key-for-tests-32bytes!")

// RatePaiseG is the vendor rate for both metals: Rs 6,000 a gram.
const RatePaiseG int64 = 600_000

// Quiet is a logger that prints nothing.
var Quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// Clock is a settable time source.
type Clock struct {
	mu sync.Mutex
	t  time.Time
}

// Now returns the current fake time.
func (c *Clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }

// Set moves the clock to t. Do it before signing anyone in: sessions are timed by this clock.
func (c *Clock) Set(t time.Time) { c.mu.Lock(); c.t = t; c.mu.Unlock() }

// Advance moves the clock forward.
func (c *Clock) Advance(d time.Duration) { c.mu.Lock(); c.t = c.t.Add(d); c.mu.Unlock() }

// Rates is a controllable vendor rate source.
type Rates struct {
	mu     sync.Mutex
	Clock  *Clock
	Rate   int64
	Open   bool
	Absent bool
}

// Vendor implements pricing.RateSource.
func (r *Rates) Vendor(context.Context, pricing.Metal) (pricing.VendorRate, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Absent {
		return pricing.VendorRate{}, false, nil
	}
	return pricing.VendorRate{RatePaiseG: r.Rate, AsOf: r.Clock.Now()}, true, nil
}

// Market implements pricing.RateSource.
func (r *Rates) Market(context.Context) (pricing.MarketState, bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Absent {
		return pricing.MarketState{}, false, nil
	}
	return pricing.MarketState{Open: r.Open, Reason: "test"}, true, nil
}

// SetAbsent makes the rate service look down.
func (r *Rates) SetAbsent(v bool) { r.mu.Lock(); r.Absent = v; r.mu.Unlock() }

// Env is one running test world with two tenants, A and B.
type Env struct {
	DB         *testutil.DB
	A, B       testutil.Tenant
	Clock      *Clock
	Rates      *Rates
	Notify     *notify.Recorder
	Auth       *auth.Service
	Pricing    *pricing.Service
	Counter    *counter.Service
	Withdrawal *withdrawal.Service
	KYC        *kyc.Service
	KYCFake    *kyc.Fake
	// SIP serves /v1/sips on the fake payment provider.
	SIP *sip.Service
	// Purchase is the online purchase service. Gateway is the fake payment gateway it talks to, registered as "razorpay".
	Purchase *purchase.Service
	Gateway  *gateway.Fake
	// ProviderConfigs is the per-tenant credential service, sealed with MasterKey ("k1"). Logs goes to ConfigLog.
	ProviderConfigs *tenantconfig.Service
	ConfigLog       *bytes.Buffer
	// APIKeys makes and checks API keys. Its logs go to ConfigLog too.
	APIKeys *apikeys.Service
	// Webhooks is the webhook service. Its consumer handlers are registered on Events.Consumer. Receivers are
	// local test servers, so the address rule and the dial guard are relaxed (see webhooks_test.go); the
	// rules themselves have their own tests.
	Webhooks *webhooks.Service
	// Support is the ticket service. Its logs go to ConfigLog. The platform support routes are mounted with a test
	// sign in: CallPlatform sends the platform user in two headers.
	Support *support.Service
	// Fraud is the fraud service behind /v1/admin/fraud. It is not attached to Withdrawal (Withdrawal.Risk) by default, so
	// the other flow tests run without checks; the fraud tests attach it with e.Withdrawal.Risk = e.Fraud.
	Fraud *fraud.Service
	// Recon is the daily reconciliation, on the fake gateway and the real purchase rows and ledger. Its logs go to ReconLog.
	Recon *recon.Service
	// Invoice issues GST invoices, credit notes and statements. Its logs go to ConfigLog.
	Invoice  *invoice.Service
	ReconLog *bytes.Buffer
	// Backup is the backup and tenant export service on an in-memory store, sealed with BackupKey. Dump is its fake
	// database dumper. BackupLog holds its logs.
	Backup      *backup.Service
	BackupStore *archive.Memory
	BackupLog   *bytes.Buffer
	// Media takes and serves uploaded pictures, on an in-memory store. Its logs go to ConfigLog.
	Media      *media.Service
	MediaStore *archive.Memory
	App        *fiber.App
	// Deps is what App was built from. The platform API is wired into it (wiring.WirePlatform).
	Deps   server.Deps
	Events *eventstest.World
	tokens []string
}

// New builds the world. The test is skipped without TEST_DATABASE_URL.
func New(t *testing.T) *Env {
	t.Helper()
	d := testutil.NewDB(t)
	e := &Env{DB: d, Notify: &notify.Recorder{}}
	e.Clock = &Clock{t: time.Now().UTC().Truncate(time.Second)}
	e.Rates = &Rates{Clock: e.Clock, Rate: RatePaiseG, Open: true}
	e.A = d.SeedTenant(t, "Shop A", "a.test", "active")
	e.B = d.SeedTenant(t, "Shop B", "b.test", "active")
	for _, tn := range []testutil.Tenant{e.A, e.B} {
		for _, m := range []string{"gold", "silver"} {
			if _, err := d.Admin.Exec(context.Background(),
				`INSERT INTO pricing_settings (tenant_id, metal, price_mode) VALUES ($1, $2::metal_t, 'dynamic')`, tn.ID, m); err != nil {
				t.Fatal(err)
			}
		}
	}

	e.Events = eventstest.New(t, d.App, d.Admin, e.Notify)
	e.Notify.Flush = func() { e.Events.Settle(t) }
	// Whatever a flow test does, no event it produced may hold a code, a token or a password.
	t.Cleanup(func() {
		secrets := append([]string{Password}, e.tokens...)
		for _, c := range e.Notify.Codes {
			secrets = append(secrets, c.OTP)
		}
		eventstest.AssertNoSecrets(t, d.Admin, secrets...)
	})

	ring, err := secretbox.NewKeyring(map[string][]byte{"k1": MasterKey}, "k1")
	if err != nil {
		t.Fatal(err)
	}
	// Keys let platform users set up their mandatory second factor. No staff role requires one here.
	if e.Auth, err = auth.NewService(d.App, e.Events.Dispatcher, auth.Config{Secret: Secret, AccessTTL: 24 * time.Hour, Keys: ring}, Quiet); err != nil {
		t.Fatal(err)
	}
	e.Auth.Now = e.Clock.Now
	e.Pricing = &pricing.Service{Store: pricing.PGStore{Pool: d.App}, Rates: e.Rates, Now: e.Clock.Now}
	if e.Counter, err = counter.New(d.App, e.Pricing, e.Events.Notifier, e.Events.Dispatcher, Secret, Quiet); err != nil {
		t.Fatal(err)
	}
	e.Counter.Now = e.Clock.Now
	if e.Withdrawal, err = withdrawal.New(d.App, e.Events.Notifier, e.Events.Dispatcher, Secret, Quiet); err != nil {
		t.Fatal(err)
	}
	e.Withdrawal.Now = e.Clock.Now
	e.KYCFake = &kyc.Fake{}
	kycReg := kyc.NewRegistry()
	if err := kycReg.Register(e.KYCFake); err != nil {
		t.Fatal(err)
	}
	if e.KYC, err = kyc.New(d.App, kycReg, "fake", e.Events.Notifier, Quiet); err != nil {
		t.Fatal(err)
	}
	e.KYC.Now = e.Clock.Now
	sipReg := sip.NewRegistry()
	if err := sipReg.Register(&sip.Fake{}); err != nil {
		t.Fatal(err)
	}
	if e.SIP, err = sip.New(d.App, e.Pricing, sipReg, sip.FixedCalendar{}, e.Events.Notifier, Quiet); err != nil {
		t.Fatal(err)
	}
	e.SIP.Now = e.Clock.Now
	// Everything the credential service and the HTTP layer log lands here, so tests can check it holds no secret.
	e.ConfigLog = &bytes.Buffer{}
	cfgLog := slog.New(slog.NewTextHandler(e.ConfigLog, &slog.HandlerOptions{Level: slog.LevelDebug}))
	e.ProviderConfigs = &tenantconfig.Service{Pool: d.App, Keys: ring, Default: tenancy.PGStore{Pool: d.App}, Log: cfgLog, Now: e.Clock.Now}
	gws := gateway.NewRegistry()
	e.Gateway = &gateway.Fake{}
	if err := gws.Register(e.Gateway); err != nil {
		t.Fatal(err)
	}
	if e.Purchase, err = purchase.New(d.App, e.Pricing, e.ProviderConfigs, gws, e.Events.Notifier, Quiet); err != nil {
		t.Fatal(err)
	}
	e.Purchase.Now = e.Clock.Now
	purchase.Register(e.Events.Consumer, e.Purchase)
	e.ReconLog = &bytes.Buffer{}
	e.Recon = &recon.Service{DB: d.App, Creds: e.ProviderConfigs, Gateways: e.Purchase.Gateways, Payments: recon.PurchaseSource{Svc: e.Purchase},
		Ledger: recon.LedgerSource{R: ledger.Reader{DB: d.App}}, Vendor: recon.NoVendor{}, Now: e.Clock.Now,
		Log: slog.New(slog.NewTextHandler(e.ReconLog, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	e.APIKeys = &apikeys.Service{Pool: d.App, Tenants: tenancy.PGStore{Pool: d.App}, Log: cfgLog, Now: e.Clock.Now}
	e.Webhooks = &webhooks.Service{Pool: d.App, Keys: ring, Tenants: tenancy.PGStore{Pool: d.App}, Bus: e.Events.Bus, Log: cfgLog, Now: e.Clock.Now,
		Client:   &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		CheckURL: func(string) error { return nil }}
	e.Webhooks.Register(e.Events.Consumer)
	e.BackupStore, e.BackupLog = archive.NewMemory(), &bytes.Buffer{}
	bkKeys, err := secretbox.NewKeyring(map[string][]byte{"b1": []byte("b1-backup-master-key-for-tests!!")}, "b1")
	if err != nil {
		t.Fatal(err)
	}
	e.Backup = &backup.Service{DB: d.App, Store: e.BackupStore, Keys: bkKeys, LinkSecret: []byte("link-secret-for-tests-0123456789abcdef"),
		Log: slog.New(slog.NewTextHandler(e.BackupLog, &slog.HandlerOptions{Level: slog.LevelDebug})), Now: e.Clock.Now}
	e.Invoice = &invoice.Service{DB: d.App, Log: cfgLog, Signer: invoice.Signer{Key: invoice.DeriveKey(Secret)}, Now: e.Clock.Now}
	e.Fraud = &fraud.Service{Pool: d.App, Bus: e.Events.Bus, Log: cfgLog, Now: e.Clock.Now, Requests: e.Withdrawal}
	if e.Support, err = support.New(d.App, e.Events.Notifier, cfgLog); err != nil {
		t.Fatal(err)
	}
	e.Support.Now = e.Clock.Now
	e.MediaStore = archive.NewMemory()
	e.Media = &media.Service{Pool: d.App, Store: e.MediaStore, Log: cfgLog, Now: e.Clock.Now}
	e.Deps = server.Deps{
		Logger: cfgLog, DB: d.App, Auth: e.Auth, Pricing: e.Pricing, Counter: e.Counter, Withdrawal: e.Withdrawal, KYC: e.KYC,
		ProviderConfigs: e.ProviderConfigs, APIKeys: e.APIKeys, Webhooks: e.Webhooks, Fraud: e.Fraud, Purchase: e.Purchase, Recon: e.Recon, Backup: e.Backup, Support: e.Support, Invoice: e.Invoice,
		SupportPlatformAuth: testPlatformAuth,
		VendorOrders:        &vendorbuy.Service{DB: d.App, Log: cfgLog, Now: e.Clock.Now},
		Wallet:              &ledger.Reader{DB: d.App, Now: e.Clock.Now},
		Plans:               func(v1 fiber.Router, a *auth.Service) { sip.Routes(v1, e.SIP, "fake", a) },
		PageConfig:          &pageconfig.Service{Pool: d.App, Now: e.Clock.Now},
		Media:               e.Media,
		PricingAdmin:        &pricing.Admin{Pool: d.App, Now: e.Clock.Now},
		Resolver:            &tenancy.Resolver{Store: tenancy.PGStore{Pool: d.App}},
	}
	wiring.WirePlatform(&e.Deps, d.App, cfgLog)
	e.App, err = server.New(e.Deps)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// Ctx is a context that carries the tenant.
func (e *Env) Ctx(tn testutil.Tenant) context.Context {
	return db.WithTenantID(context.Background(), tn.ID)
}

// Session is a signed in user.
type Session struct {
	Tenant    testutil.Tenant
	Token     string
	UUID      string
	Principal auth.Principal
}

// Staff seeds a staff user of the role and signs them in.
func (e *Env) Staff(t *testing.T, tn testutil.Tenant, email, role string) Session {
	t.Helper()
	h, err := auth.HashPassword(Password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.DB.Admin.Exec(context.Background(),
		`INSERT INTO staff_users (tenant_id, email, role, password_hash) VALUES ($1, $2, $3::staff_role_t, $4)`,
		tn.ID, email, role, h); err != nil {
		t.Fatal(err)
	}
	tok, err := e.Auth.StaffLogin(e.Ctx(tn), email, Password, auth.Meta{IP: "10.0.0.2"})
	if err != nil {
		t.Fatal(err)
	}
	return e.session(t, tn, tok)
}

// Customer signs a customer in through the real one time code flow, creating the account.
func (e *Env) Customer(t *testing.T, tn testutil.Tenant, phone string) Session {
	t.Helper()
	ctx := e.Ctx(tn)
	if _, err := e.Auth.RequestOTP(ctx, phone, auth.Meta{IP: "10.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	sent, ok := e.Notify.LastCodeFor(phone)
	if !ok {
		t.Fatal("no login code was delivered")
	}
	tok, err := e.Auth.VerifyOTP(ctx, phone, sent.OTP, auth.Meta{IP: "10.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	// Seeded customers are fully verified so tests can move real sums; tests of the KYC limit lower it again.
	if _, err := e.DB.Admin.Exec(context.Background(),
		`UPDATE customers SET kyc_tier = 'full', kyc_provider = 'seed', kyc_verified_at = now() WHERE uuid = $1::uuid`, tok.Subject.UUID); err != nil {
		t.Fatal(err)
	}
	return e.session(t, tn, tok)
}

func (e *Env) session(t *testing.T, tn testutil.Tenant, tok auth.Tokens) Session {
	t.Helper()
	e.tokens = append(e.tokens, tok.AccessToken, tok.RefreshToken)
	p, err := e.Auth.Authenticate(e.Ctx(tn), tok.AccessToken)
	if err != nil {
		t.Fatal(err)
	}
	return Session{Tenant: tn, Token: tok.AccessToken, UUID: tok.Subject.UUID, Principal: p}
}

// Resp is an HTTP answer.
type Resp struct {
	Status int
	Header http.Header
	Body   map[string]any
}

// Str reads a string field.
func (r Resp) Str(k string) string { s, _ := r.Body[k].(string); return s }

// Int reads a whole number field.
func (r Resp) Int(k string) int64 { f, _ := r.Body[k].(float64); return int64(f) }

// ErrCode is the error code of a failed answer.
func (r Resp) ErrCode() string {
	m, _ := r.Body["error"].(map[string]any)
	s, _ := m["code"].(string)
	return s
}

// Call sends a JSON request to the app on the tenant's host.
func (e *Env) Call(t *testing.T, s Session, method, path, key string, body any) Resp {
	t.Helper()
	return e.CallTenant(t, s.Tenant, s.Token, method, path, key, body)
}

// CallTenant is Call with an explicit tenant and token, for requests that cross tenants on purpose.
func (e *Env) CallTenant(t *testing.T, tn testutil.Tenant, token, method, path, key string, body any) Resp {
	t.Helper()
	r, err := e.TryCallTenant(tn, token, method, path, key, body)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// TryCall is Call for goroutines: it never touches t, so a transport error comes back to the test goroutine.
func (e *Env) TryCall(s Session, method, path, key string, body any) (Resp, error) {
	return e.TryCallTenant(s.Tenant, s.Token, method, path, key, body)
}

// TryCallTenant is CallTenant for goroutines: it returns the transport error instead of failing the test.
func (e *Env) TryCallTenant(tn testutil.Tenant, token, method, path, key string, body any) (Resp, error) {
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Host = tn.Domain
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := e.App.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		return Resp{}, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return Resp{Status: resp.StatusCode, Header: resp.Header, Body: m}, nil
}

// Count runs a count query as the owner, bypassing row-level security.
func (e *Env) Count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := e.DB.Admin.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// BalanceMg is the derived balance of a customer's wallet, read as the owner.
func (e *Env) BalanceMg(t *testing.T, customerUUID, metal string) int64 {
	t.Helper()
	var n int64
	if err := e.DB.Admin.QueryRow(context.Background(),
		`SELECT COALESCE(SUM(l.quantity_mg), 0)::bigint FROM ledger_entries l
		 JOIN wallets w ON w.id = l.wallet_id JOIN customers c ON c.id = w.customer_id
		 WHERE c.uuid = $1::uuid AND w.metal = $2::metal_t`, customerUUID, metal).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

var keySeq atomic.Int64

// Key returns a fresh idempotency key.
func Key(prefix string) string {
	return fmt.Sprintf("%s-%d-%d", prefix, time.Now().UnixNano(), keySeq.Add(1))
}

// Fund credits a customer's wallet through the real counter flow and returns the quantity credited.
func (e *Env) Fund(t *testing.T, staff, customer Session, metal string, amountPaise int64) int64 {
	t.Helper()
	cr := e.Call(t, staff, "POST", "/v1/counter/credits", Key("fund"),
		map[string]any{"customer_uuid": customer.UUID, "metal": metal, "amount_paise": amountPaise})
	if cr.Status != 201 {
		t.Fatalf("fund create: %d %v", cr.Status, cr.Body)
	}
	code, ok := e.Notify.LastCode()
	if !ok {
		t.Fatal("no code sent")
	}
	cf := e.Call(t, staff, "POST", "/v1/counter/credits/"+cr.Str("uuid")+"/confirm", "", map[string]any{"otp": code.OTP})
	if cf.Status != 200 {
		t.Fatalf("fund confirm: %d %v", cf.Status, cf.Body)
	}
	return cf.Int("quantity_mg")
}

// PaymentCreds are the payment credentials a test gives a tenant. Each tenant gets its own.
type PaymentCreds struct{ KeyID, KeySecret, WebhookSecret string }

// ConfigurePayments stores Razorpay credentials for the tenant through the real credential service and returns them.
func (e *Env) ConfigurePayments(t *testing.T, tn testutil.Tenant) PaymentCreds {
	t.Helper()
	c := PaymentCreds{KeyID: "rzp_test_" + tn.Domain, KeySecret: "keysecret-" + tn.Domain, WebhookSecret: "whsecret-" + tn.Domain}
	_, err := e.ProviderConfigs.Set(e.Ctx(tn), tenantconfig.Actor{IP: "10.0.0.9"}, tenantconfig.KindPayment, "razorpay",
		tenantconfig.Creds{"key_id": c.KeyID, "key_secret": c.KeySecret, "webhook_secret": c.WebhookSecret})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TryCallKeyHeader sends GET /integration/v1/whoami with the key in the X-API-Key header and returns the status.
func (e *Env) TryCallKeyHeader(t *testing.T, host, key string) int {
	t.Helper()
	req := httptest.NewRequest("GET", "/integration/v1/whoami", nil)
	req.Host = host
	req.Header.Set("X-API-Key", key)
	resp, err := e.App.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	return resp.StatusCode
}

// testPlatformAuth stands in for the platform sign in, which does not exist yet: the platform user is read from
// two headers. It is only ever wired in this harness.
func testPlatformAuth(c fiber.Ctx) error {
	id := c.Get("X-Test-Platform-User")
	if id == "" {
		return c.SendStatus(fiber.StatusUnauthorized)
	}
	c.SetContext(support.WithPlatformUser(c.Context(), support.PlatformUser{UUID: id, Role: c.Get("X-Test-Platform-Role")}))
	return c.Next()
}

// CallPlatform sends a JSON request to the platform support routes as the platform user with the given role.
func (e *Env) CallPlatform(t *testing.T, userUUID, role, method, path, key string, body any) Resp {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Host = "platform.test"
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if userUUID != "" {
		req.Header.Set("X-Test-Platform-User", userUUID)
		req.Header.Set("X-Test-Platform-Role", role)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := e.App.Test(req, fiber.TestConfig{Timeout: 30 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return Resp{Status: resp.StatusCode, Body: m}
}
