package wiring_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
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
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/wiring"
)

const shopRatePaiseG int64 = 600_000

// logBuffer collects the processes' logs. The log sender writes one time codes there.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) codes() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, line := range bytes.Split(l.b.Bytes(), []byte("\n")) {
		var rec struct {
			OTP string `json:"otp"`
		}
		if json.Unmarshal(line, &rec) == nil && rec.OTP != "" {
			out = append(out, rec.OTP)
		}
	}
	return out
}

// shop is the api built by the production wiring, with a worker delivering sign in codes.
type shop struct {
	env  env
	deps server.Deps
	app  *fiber.App
	logs *logBuffer
	a, b testutil.Tenant
}

// newShop builds the real wiring. change may replace a collaborator before the server is built.
func newQuoteShop(t *testing.T, change func(*server.Deps)) *shop {
	t.Helper()
	return newQuoteShopWith(t, nil, change)
}

// newQuoteShopWith is newQuoteShop with a change to the configuration first.
func newQuoteShopWith(t *testing.T, configure func(*env), change func(*server.Deps)) *shop {
	t.Helper()
	s := &shop{env: newEnv(t), logs: &logBuffer{}}
	if configure != nil {
		configure(&s.env)
	}
	s.env.cfg.Secrets = config.Secrets{Keys: "k1:" + base64.StdEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))}
	s.a = s.env.db.SeedTenant(t, "A", "a.test", "active")
	s.b = s.env.db.SeedTenant(t, "B", "b.test", "active")
	for _, tn := range []testutil.Tenant{s.a, s.b} {
		if _, err := s.env.db.Admin.Exec(context.Background(),
			`INSERT INTO pricing_settings (tenant_id, metal, price_mode, fixed_rate_paise_g) VALUES ($1, 'gold', 'fixed', $2)`,
			tn.ID, shopRatePaiseG); err != nil {
			t.Fatal(err)
		}
	}

	c, err := wiring.Open(context.Background(), s.env.cfg, slog.New(slog.NewJSONHandler(s.logs, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	if err := c.Redis.FlushDB(context.Background()).Err(); err != nil {
		t.Fatal(err)
	}
	if s.deps, err = c.APIDeps(); err != nil {
		t.Fatal(err)
	}
	if change != nil {
		change(&s.deps)
	}
	if s.app, err = server.New(s.deps); err != nil {
		t.Fatal(err)
	}
	w, err := c.NewWorker()
	if err != nil {
		t.Fatal(err)
	}
	serve(t, c, w)
	return s
}

type answer struct {
	status int
	body   map[string]any
}

func (s *shop) call(t *testing.T, host, token, method, path, key string, body any) answer {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Host = host
	req.Header.Set("Content-Type", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	resp, err := s.app.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	out := answer{status: resp.StatusCode}
	raw, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(raw, &out.body)
	return out
}

// customer signs in over HTTP with a one time code and returns the access token. The account is fully verified, so
// the KYC limit plays no part.
func (s *shop) customer(t *testing.T, tn testutil.Tenant, phone string) string {
	t.Helper()
	before := len(s.logs.codes())
	if r := s.call(t, tn.Domain, "", http.MethodPost, "/v1/auth/customer/otp/request", "", map[string]any{"phone": phone}); r.status != http.StatusAccepted {
		t.Fatalf("otp request: %d %v", r.status, r.body)
	}
	waitFor(t, "sign in code", func() bool { return len(s.logs.codes()) > before })
	r := s.call(t, tn.Domain, "", http.MethodPost, "/v1/auth/customer/otp/verify", "",
		map[string]any{"phone": phone, "otp": s.logs.codes()[before]})
	token, _ := r.body["access_token"].(string)
	if r.status != http.StatusOK || token == "" {
		t.Fatalf("otp verify: %d %v", r.status, r.body)
	}
	if _, err := s.env.db.Admin.Exec(context.Background(),
		`UPDATE customers SET kyc_tier = 'full', kyc_provider = 'seed', kyc_verified_at = now() WHERE tenant_id = $1`, tn.ID); err != nil {
		t.Fatal(err)
	}
	return token
}

func (s *shop) staff(t *testing.T, tn testutil.Tenant) string {
	t.Helper()
	const password = "a-long-staff-password"
	h, err := auth.HashPassword(password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.env.db.Admin.Exec(context.Background(),
		`INSERT INTO staff_users (tenant_id, email, role, password_hash) VALUES ($1, 'counter@example.com', 'counter_staff', $2)`,
		tn.ID, h); err != nil {
		t.Fatal(err)
	}
	r := s.call(t, tn.Domain, "", http.MethodPost, "/v1/auth/staff/login", "",
		map[string]any{"email": "counter@example.com", "password": password})
	token, _ := r.body["access_token"].(string)
	if r.status != http.StatusOK || token == "" {
		t.Fatalf("staff login: %d %v", r.status, r.body)
	}
	return token
}

var quoteRequest = map[string]any{"metal": "gold", "amount_paise": shopRatePaiseG}

func TestWiredQuoteRoutesAreOnlyForTheShopsCustomers(t *testing.T) {
	s := newQuoteShop(t, nil)
	cust := s.customer(t, s.a, "9876500001")
	other := s.customer(t, s.a, "9876500002")

	q := s.call(t, s.a.Domain, cust, http.MethodPost, "/v1/quotes", "", quoteRequest)
	id, _ := q.body["uuid"].(string)
	if q.status != http.StatusCreated || id == "" {
		t.Fatalf("create quote: %d %v", q.status, q.body)
	}
	if r := s.call(t, s.a.Domain, cust, http.MethodGet, "/v1/quotes/"+id, "", nil); r.status != http.StatusOK || r.body["uuid"] != id {
		t.Fatalf("read quote: %d %v", r.status, r.body)
	}
	if r := s.call(t, s.a.Domain, other, http.MethodGet, "/v1/quotes/"+id, "", nil); r.status != http.StatusNotFound {
		t.Fatalf("another customer reads the quote: %d %v", r.status, r.body)
	}

	for name, c := range map[string]struct {
		host, token string
		want        int
	}{
		"nobody signed in":           {s.a.Domain, "", http.StatusUnauthorized},
		"made up token":              {s.a.Domain, "not-a-token", http.StatusUnauthorized},
		"customer of another tenant": {s.b.Domain, cust, http.StatusUnauthorized},
		"staff of the tenant":        {s.a.Domain, s.staff(t, s.a), http.StatusForbidden},
	} {
		if r := s.call(t, c.host, c.token, http.MethodPost, "/v1/quotes", "", quoteRequest); r.status != c.want {
			t.Errorf("%s, create: %d %v, want %d", name, r.status, r.body, c.want)
		}
		if r := s.call(t, c.host, c.token, http.MethodGet, "/v1/quotes/"+id, "", nil); r.status != c.want {
			t.Errorf("%s, read: %d %v, want %d", name, r.status, r.body, c.want)
		}
	}
	// Prices stay public.
	if r := s.call(t, s.a.Domain, "", http.MethodGet, "/v1/rates", "", nil); r.status != http.StatusOK {
		t.Fatalf("rates: %d %v", r.status, r.body)
	}
}

// The storefront quotes first and then buys at the rate it showed. Everything is the production wiring except the
// payment gateway, which would otherwise call the provider.
func TestWiredOnlinePurchaseAtAQuotedRate(t *testing.T) {
	s := newQuoteShop(t, func(d *server.Deps) {
		reg := gateway.NewRegistry()
		if err := reg.Register(&gateway.Fake{}); err != nil {
			t.Fatal(err)
		}
		d.Purchase.Gateways = reg
	})
	if _, err := s.deps.ProviderConfigs.Set(db.WithTenantID(context.Background(), s.a.ID), tenantconfig.Actor{IP: "10.0.0.9"},
		tenantconfig.KindPayment, "razorpay",
		tenantconfig.Creds{"key_id": "rzp_test_a", "key_secret": "keysecret-a", "webhook_secret": "whsecret-a"}); err != nil {
		t.Fatal(err)
	}
	cust := s.customer(t, s.a, "9876500003")

	q := s.call(t, s.a.Domain, cust, http.MethodPost, "/v1/quotes", "", quoteRequest)
	if q.status != http.StatusCreated {
		t.Fatalf("create quote: %d %v", q.status, q.body)
	}
	p := s.call(t, s.a.Domain, cust, http.MethodPost, "/v1/purchases", "buy-quoted-0000000001", map[string]any{
		"metal": "gold", "amount_paise": shopRatePaiseG, "displayed_rate_paise_g": q.body["final_rate_paise_g"]})
	if p.status != http.StatusCreated {
		t.Fatalf("create purchase: %d %v", p.status, p.body)
	}
	if p.body["rate_paise_g"] != q.body["final_rate_paise_g"] || p.body["quantity_mg"] != q.body["quantity_mg"] ||
		p.body["order_id"] == "" || p.body["order_id"] == nil {
		t.Fatalf("purchase %v does not match quote %v", p.body, q.body)
	}
}
