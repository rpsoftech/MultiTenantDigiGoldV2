package pricing_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
)

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

type memStore struct {
	quotes map[string]pricing.Quote
}

func (m *memStore) Settings(_ context.Context, metal pricing.Metal) (pricing.Settings, error) {
	switch metal {
	case pricing.Gold:
		return pricing.Settings{Metal: pricing.Gold, Mode: pricing.Dynamic, MarginType: pricing.MarginFixedAmount, MarginValue: 50_000,
			GSTEnabled: true, GSTBps: 300, MinPurchasePaise: 10_000, MaxTxnNoKYCPaise: 5_000_000}, nil
	case pricing.Silver:
		return pricing.Settings{Metal: pricing.Silver, Mode: pricing.Fixed, FixedRatePaiseG: 9_000, MarginType: pricing.MarginNone}, nil
	}
	return pricing.Settings{}, pricing.ErrNoSettings
}

func (m *memStore) AllSettings(ctx context.Context) ([]pricing.Settings, error) {
	g, _ := m.Settings(ctx, pricing.Gold)
	s, _ := m.Settings(ctx, pricing.Silver)
	return []pricing.Settings{g, s}, nil
}

func (m *memStore) Customer(_ context.Context, id string) (pricing.Customer, error) {
	switch id {
	case "c1":
		return pricing.Customer{ID: 1, UUID: "c1", KYC: pricing.KYCNone}, nil
	case "c2":
		return pricing.Customer{ID: 2, UUID: "c2", KYC: pricing.KYCFull}, nil
	}
	return pricing.Customer{}, pricing.ErrCustomerNotFound
}

func (m *memStore) SaveQuote(_ context.Context, cid int64, q pricing.Quote) (string, error) {
	q.UUID = "00000000-0000-0000-0000-00000000000" + string(rune('0'+len(m.quotes)+1))
	q.CustomerUUID = map[int64]string{1: "c1", 2: "c2"}[cid]
	m.quotes[q.UUID] = q
	return q.UUID, nil
}

func (m *memStore) Quote(_ context.Context, cid int64, id string) (pricing.Quote, error) {
	q, ok := m.quotes[id]
	if !ok || q.CustomerUUID != map[int64]string{1: "c1", 2: "c2"}[cid] {
		return pricing.Quote{}, pricing.ErrQuoteNotFound
	}
	return q, nil
}

type rates struct {
	open bool
	age  time.Duration
	down bool
}

func (r *rates) Vendor(_ context.Context, _ pricing.Metal) (pricing.VendorRate, bool, error) {
	return pricing.VendorRate{RatePaiseG: 7_500_000, AsOf: time.Now().Add(-r.age)}, true, nil
}

func (r *rates) Market(context.Context) (pricing.MarketState, bool, error) {
	return pricing.MarketState{Open: r.open, Reason: "weekend"}, !r.down, nil
}

func app(t *testing.T, r *rates, signedIn string) *fiber.App {
	t.Helper()
	svc := &pricing.Service{Store: &memStore{quotes: map[string]pricing.Quote{}}, Rates: r}
	a := fiber.New()
	var who pricing.CustomerFunc
	if signedIn != "" {
		who = func(c fiber.Ctx) (string, bool) {
			if h := c.Get("X-Test-Customer"); h != "" {
				return h, true
			}
			return "", false
		}
	}
	pricing.Routes(a.Group("/v1"), svc, who, quiet)
	return a
}

func call(t *testing.T, a *fiber.App, method, path, body, customer string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	if customer != "" {
		req.Header.Set("X-Test-Customer", customer)
	}
	resp, err := a.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	b, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(b, &out)
	return resp.StatusCode, out
}

func TestRatesEndpoint(t *testing.T) {
	a := app(t, &rates{open: true}, "")
	code, body := call(t, a, "GET", "/v1/rates", "", "")
	if code != 200 {
		t.Fatalf("%d %v", code, body)
	}
	list := body["rates"].([]any)
	gold, silver := list[0].(map[string]any), list[1].(map[string]any)
	if gold["available"] != true || gold["final_rate_paise_g"].(float64) != 7_500_000+50_000+226_500 || gold["mode"] != "dynamic" {
		t.Fatalf("gold: %v", gold)
	}
	if silver["final_rate_paise_g"].(float64) != 9_000 || silver["mode"] != "fixed" {
		t.Fatalf("silver: %v", silver)
	}
	for _, p := range list {
		for k := range p.(map[string]any) {
			if strings.Contains(k, "tenant") || k == "id" {
				t.Fatalf("leaks %s", k)
			}
		}
	}
}

func TestRatesEndpointMarketClosed(t *testing.T) {
	a := app(t, &rates{open: false}, "")
	code, body := call(t, a, "GET", "/v1/rates", "", "")
	if code != 200 {
		t.Fatal(code)
	}
	list := body["rates"].([]any)
	gold, silver := list[0].(map[string]any), list[1].(map[string]any)
	if gold["available"] != false || gold["reason"] != "market_closed" || gold["final_rate_paise_g"] != nil {
		t.Fatalf("gold: %v", gold)
	}
	if silver["available"] != true {
		t.Fatalf("fixed silver should still trade: %v", silver)
	}
}

func TestQuoteRoutesNeedSignIn(t *testing.T) {
	a := app(t, &rates{open: true}, "yes")
	if code, _ := call(t, a, "POST", "/v1/quotes", `{"metal":"gold","amount_paise":100000}`, ""); code != 401 {
		t.Fatalf("post: %d", code)
	}
	if code, _ := call(t, a, "GET", "/v1/quotes/abc", "", ""); code != 401 {
		t.Fatalf("get: %d", code)
	}
}

func TestQuoteRoutesAbsentWithoutSignIn(t *testing.T) {
	a := app(t, &rates{open: true}, "")
	if code, _ := call(t, a, "POST", "/v1/quotes", `{"metal":"gold","amount_paise":100000}`, "c1"); code != 404 && code != 405 {
		t.Fatalf("quote route exists without sign in: %d", code)
	}
}

func TestQuoteLifecycle(t *testing.T) {
	a := app(t, &rates{open: true}, "yes")
	code, q := call(t, a, "POST", "/v1/quotes", `{"metal":"gold","amount_paise":1000000}`, "c1")
	if code != 201 {
		t.Fatalf("%d %v", code, q)
	}
	if q["final_rate_paise_g"].(float64) != 7_776_500 || q["quantity_mg"].(float64) != 128 || q["amount_paise"].(float64) != 1_000_000 {
		t.Fatalf("%v", q)
	}
	if q["expired"] != false || q["uuid"] == "" {
		t.Fatalf("%v", q)
	}
	for k := range q {
		if k == "id" || k == "customer_id" || k == "tenant_id" {
			t.Fatalf("leaks internal field %s", k)
		}
	}
	id := q["uuid"].(string)
	code, got := call(t, a, "GET", "/v1/quotes/"+id, "", "c1")
	if code != 200 || got["uuid"] != id {
		t.Fatalf("%d %v", code, got)
	}
	// Someone else's quote is not found, not forbidden, so uuids cannot be probed.
	if code, _ := call(t, a, "GET", "/v1/quotes/"+id, "", "c2"); code != 404 {
		t.Fatalf("other customer: %d", code)
	}
	if code, _ := call(t, a, "GET", "/v1/quotes/00000000-0000-0000-0000-000000000099", "", "c1"); code != 404 {
		t.Fatalf("missing: %d", code)
	}
}

func TestQuoteErrors(t *testing.T) {
	cases := []struct {
		name   string
		r      *rates
		body   string
		user   string
		status int
		code   string
	}{
		{"floats refused", &rates{open: true}, `{"metal":"gold","amount_paise":1000.5}`, "c1", 400, "bad_body"},
		{"garbage body", &rates{open: true}, `{`, "c1", 400, "bad_body"},
		{"string amount refused", &rates{open: true}, `{"metal":"gold","amount_paise":"100000"}`, "c1", 400, "bad_body"},
		{"nothing asked", &rates{open: true}, `{"metal":"gold"}`, "c1", 400, "bad_request"},
		{"both asked", &rates{open: true}, `{"metal":"gold","amount_paise":100000,"quantity_mg":5}`, "c1", 400, "bad_request"},
		{"unknown metal", &rates{open: true}, `{"metal":"tin","amount_paise":100000}`, "c1", 400, "bad_metal"},
		{"below minimum", &rates{open: true}, `{"metal":"gold","amount_paise":9999}`, "c1", 422, "below_minimum"},
		{"needs kyc", &rates{open: true}, `{"metal":"gold","amount_paise":5000001}`, "c1", 422, "kyc_required"},
		{"too small", &rates{open: true}, `{"metal":"silver","amount_paise":8}`, "c1", 422, "too_small"},
		{"market closed", &rates{open: false}, `{"metal":"gold","amount_paise":100000}`, "c1", 503, "market_closed"},
		{"stale rate", &rates{open: true, age: time.Minute}, `{"metal":"gold","amount_paise":100000}`, "c1", 503, "stale_rate"},
		{"rate service down", &rates{open: true, down: true}, `{"metal":"gold","amount_paise":100000}`, "c1", 503, "rates_unavailable"},
		{"unknown customer", &rates{open: true}, `{"metal":"gold","amount_paise":100000}`, "ghost", 404, "customer_not_found"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, body := call(t, app(t, c.r, "yes"), "POST", "/v1/quotes", c.body, c.user)
			if code != c.status {
				t.Fatalf("status %d want %d: %v", code, c.status, body)
			}
			if got := body["error"].(map[string]any)["code"]; got != c.code {
				t.Fatalf("code %v want %s", got, c.code)
			}
		})
	}
}

func TestExpiredQuoteIsGone(t *testing.T) {
	r := &rates{open: true}
	svc := &pricing.Service{Store: &memStore{quotes: map[string]pricing.Quote{}}, Rates: r}
	a := fiber.New()
	pricing.Routes(a.Group("/v1"), svc, func(c fiber.Ctx) (string, bool) { return "c1", true }, quiet)
	code, q := call(t, a, "POST", "/v1/quotes", `{"metal":"gold","amount_paise":100000}`, "")
	if code != 201 {
		t.Fatal(code, q)
	}
	svc.Now = func() time.Time { return time.Now().Add(4 * time.Minute) }
	code, got := call(t, a, "GET", "/v1/quotes/"+q["uuid"].(string), "", "")
	if code != 410 || got["expired"] != true {
		t.Fatalf("%d %v", code, got)
	}
}
