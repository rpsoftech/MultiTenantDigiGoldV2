package pricing

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

type fakeStore struct {
	mu        sync.Mutex
	settings  map[Metal]Settings
	customers map[string]Customer
	quotes    map[string]map[int64]Quote // quote uuid -> customer id -> quote
	next      int
}

func newFakeStore() *fakeStore {
	return &fakeStore{
		settings:  map[Metal]Settings{},
		customers: map[string]Customer{"cust-none": {ID: 1, UUID: "cust-none", KYC: KYCNone}, "cust-full": {ID: 2, UUID: "cust-full", KYC: KYCFull}},
		quotes:    map[string]map[int64]Quote{},
	}
}

func (f *fakeStore) Settings(_ context.Context, m Metal) (Settings, error) {
	s, ok := f.settings[m]
	if !ok {
		return Settings{}, ErrNoSettings
	}
	return s, nil
}

func (f *fakeStore) AllSettings(_ context.Context) ([]Settings, error) {
	var out []Settings
	for _, m := range []Metal{Gold, Silver} {
		if s, ok := f.settings[m]; ok {
			out = append(out, s)
		}
	}
	return out, nil
}

func (f *fakeStore) Customer(_ context.Context, id string) (Customer, error) {
	c, ok := f.customers[id]
	if !ok {
		return Customer{}, ErrCustomerNotFound
	}
	return c, nil
}

func (f *fakeStore) SaveQuote(_ context.Context, cid int64, q Quote) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next++
	q.UUID = fmt.Sprintf("q-%d", f.next)
	f.quotes[q.UUID] = map[int64]Quote{cid: q}
	return q.UUID, nil
}

func (f *fakeStore) Quote(_ context.Context, cid int64, id string) (Quote, error) {
	q, ok := f.quotes[id][cid]
	if !ok {
		return Quote{}, ErrQuoteNotFound
	}
	return q, nil
}

type fakeRates struct {
	vendor    map[Metal]VendorRate
	market    MarketState
	hasMarket bool
	err       error
}

func (f *fakeRates) Vendor(_ context.Context, m Metal) (VendorRate, bool, error) {
	r, ok := f.vendor[m]
	return r, ok, f.err
}

func (f *fakeRates) Market(context.Context) (MarketState, bool, error) {
	return f.market, f.hasMarket, f.err
}

var t0 = time.Date(2026, 12, 7, 6, 30, 0, 0, time.UTC) // Monday 12:00 India time

func newSvc(t *testing.T) (*Service, *fakeStore, *fakeRates, *time.Time) {
	t.Helper()
	st := newFakeStore()
	st.settings[Gold] = Settings{Metal: Gold, Mode: Dynamic, MarginType: MarginPercent, MarginValue: 200, GSTEnabled: true, GSTBps: 300,
		MinPurchasePaise: 10_000, MaxTxnNoKYCPaise: 5_000_000, MaxTxnFullKYCPaise: 20_000_000}
	st.settings[Silver] = Settings{Metal: Silver, Mode: Fixed, FixedRatePaiseG: 9_000, MarginType: MarginNone, MinPurchasePaise: 100}
	rt := &fakeRates{
		vendor:    map[Metal]VendorRate{Gold: {7_500_000, t0.Add(-5 * time.Second)}, Silver: {9_000, t0.Add(-5 * time.Second)}},
		market:    MarketState{Open: true, Reason: "open"},
		hasMarket: true,
	}
	now := t0
	return &Service{Store: st, Rates: rt, Now: func() time.Time { return now }}, st, rt, &now
}

func TestCreateQuoteByAmountAndByQuantity(t *testing.T) {
	svc, _, _, _ := newSvc(t)
	ctx := context.Background()
	// Gold final rate: 7,500,000 + 2% (150,000) + 3% GST on 7,650,000 (229,500) = 7,879,500
	q, err := svc.CreateQuote(ctx, QuoteRequest{CustomerUUID: "cust-none", Metal: Gold, AmountPaise: 1_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if q.Breakdown.FinalRatePaiseG != 7_879_500 || q.QuantityMg != 126 || q.AmountPaise != 1_000_000 { // 126.9 mg floors
		t.Fatalf("%+v", q)
	}
	if q.UUID == "" || q.GSTBps != 300 || q.MarginType != MarginPercent || q.MarginValue != 200 {
		t.Fatalf("quote details: %+v", q)
	}
	if got := q.ExpiresAt.Sub(q.CreatedAt); got != DefaultQuoteTTL {
		t.Fatalf("lock %v", got)
	}

	q2, err := svc.CreateQuote(ctx, QuoteRequest{CustomerUUID: "cust-none", Metal: Gold, QuantityMg: 100})
	if err != nil {
		t.Fatal(err)
	}
	// 100 mg * 7,879,500 / 1000 = 788,  rounded up from 787,950
	if q2.AmountPaise != 787_950 || q2.QuantityMg != 100 {
		t.Fatalf("%+v", q2)
	}
	if q2.UUID == q.UUID {
		t.Fatal("two quotes share a uuid")
	}
}

func TestQuoteRequestShape(t *testing.T) {
	svc, _, _, _ := newSvc(t)
	cases := []struct {
		name string
		req  QuoteRequest
		want error
	}{
		{"neither amount nor quantity", QuoteRequest{CustomerUUID: "cust-none", Metal: Gold}, ErrBadRequest},
		{"both amount and quantity", QuoteRequest{CustomerUUID: "cust-none", Metal: Gold, AmountPaise: 100_000, QuantityMg: 10}, ErrBadRequest},
		{"negative amount", QuoteRequest{CustomerUUID: "cust-none", Metal: Gold, AmountPaise: -1}, ErrBadRequest},
		{"negative quantity", QuoteRequest{CustomerUUID: "cust-none", Metal: Gold, QuantityMg: -1}, ErrBadRequest},
		{"unknown metal", QuoteRequest{CustomerUUID: "cust-none", Metal: "tin", AmountPaise: 100_000}, ErrBadMetal},
		{"unknown customer", QuoteRequest{CustomerUUID: "nobody", Metal: Gold, AmountPaise: 100_000}, ErrCustomerNotFound},
		{"metal not configured", QuoteRequest{CustomerUUID: "cust-none", Metal: Gold, AmountPaise: 100_000}, nil}, // replaced below
	}
	cases = cases[:len(cases)-1]
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := svc.CreateQuote(context.Background(), c.req); !errors.Is(err, c.want) {
				t.Fatalf("got %v want %v", err, c.want)
			}
		})
	}
	delete(svc.Store.(*fakeStore).settings, Silver)
	if _, err := svc.CreateQuote(context.Background(), QuoteRequest{CustomerUUID: "cust-none", Metal: Silver, AmountPaise: 100_000}); !errors.Is(err, ErrNoSettings) {
		t.Fatalf("unconfigured metal: %v", err)
	}
}

func TestQuoteLimits(t *testing.T) {
	svc, _, _, _ := newSvc(t)
	cases := []struct {
		name     string
		customer string
		amount   int64
		want     error
	}{
		{"below minimum", "cust-none", 9_999, ErrBelowMinimum},
		{"at minimum", "cust-none", 10_000, nil},
		{"no kyc at limit", "cust-none", 5_000_000, nil},
		{"no kyc over limit needs kyc", "cust-none", 5_000_001, ErrKYCRequired},
		{"full kyc over the no kyc limit", "cust-full", 5_000_001, nil},
		{"full kyc at limit", "cust-full", 20_000_000, nil},
		{"full kyc over limit", "cust-full", 20_000_001, ErrOverLimit},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := svc.CreateQuote(context.Background(), QuoteRequest{CustomerUUID: c.customer, Metal: Gold, AmountPaise: c.amount})
			if !errors.Is(err, c.want) {
				t.Fatalf("got %v want %v", err, c.want)
			}
		})
	}
}

func TestQuoteLimitAppliesToAmountFromQuantity(t *testing.T) {
	svc, _, _, _ := newSvc(t)
	// 1000 mg costs 7,879,500 paise, over the no-KYC limit.
	_, err := svc.CreateQuote(context.Background(), QuoteRequest{CustomerUUID: "cust-none", Metal: Gold, QuantityMg: 1000})
	if !errors.Is(err, ErrKYCRequired) {
		t.Fatalf("got %v", err)
	}
	if _, err := svc.CreateQuote(context.Background(), QuoteRequest{CustomerUUID: "cust-full", Metal: Gold, QuantityMg: 1000}); err != nil {
		t.Fatal(err)
	}
}

func TestQuoteLockExpires(t *testing.T) {
	svc, _, _, now := newSvc(t)
	ctx := context.Background()
	q, err := svc.CreateQuote(ctx, QuoteRequest{CustomerUUID: "cust-none", Metal: Gold, AmountPaise: 100_000})
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		after   time.Duration
		expired bool
	}{
		{0, false}, {time.Minute, false}, {149 * time.Second, false}, {150 * time.Second, true}, {10 * time.Minute, true},
	}
	for _, c := range cases {
		*now = t0.Add(c.after)
		got, err := svc.GetQuote(ctx, "cust-none", q.UUID)
		if c.expired {
			if !errors.Is(err, ErrQuoteExpired) || got.UUID != q.UUID {
				t.Fatalf("after %v: %v", c.after, err)
			}
		} else if err != nil || got.AmountPaise != q.AmountPaise {
			t.Fatalf("after %v: %v", c.after, err)
		}
	}
}

func TestQuoteIsPrivateToItsCustomer(t *testing.T) {
	svc, _, _, _ := newSvc(t)
	ctx := context.Background()
	q, _ := svc.CreateQuote(ctx, QuoteRequest{CustomerUUID: "cust-none", Metal: Gold, AmountPaise: 100_000})
	if _, err := svc.GetQuote(ctx, "cust-full", q.UUID); !errors.Is(err, ErrQuoteNotFound) {
		t.Fatalf("other customer read the quote: %v", err)
	}
	if _, err := svc.GetQuote(ctx, "cust-none", "missing"); !errors.Is(err, ErrQuoteNotFound) {
		t.Fatal(err)
	}
	if _, err := svc.GetQuote(ctx, "nobody", q.UUID); !errors.Is(err, ErrCustomerNotFound) {
		t.Fatal(err)
	}
}

func TestQuoteTTLIsClampedToTwoToThreeMinutes(t *testing.T) {
	for _, c := range []struct{ set, want time.Duration }{
		{0, DefaultQuoteTTL}, {time.Second, MinQuoteTTL}, {MinQuoteTTL, MinQuoteTTL}, {150 * time.Second, 150 * time.Second},
		{MaxQuoteTTL, MaxQuoteTTL}, {time.Hour, MaxQuoteTTL}, {-time.Minute, MinQuoteTTL},
	} {
		svc, _, _, _ := newSvc(t)
		svc.QuoteTTL = c.set
		q, err := svc.CreateQuote(context.Background(), QuoteRequest{CustomerUUID: "cust-none", Metal: Gold, AmountPaise: 100_000})
		if err != nil {
			t.Fatal(err)
		}
		if got := q.ExpiresAt.Sub(q.CreatedAt); got != c.want {
			t.Fatalf("ttl %v gave lock %v want %v", c.set, got, c.want)
		}
	}
}

func TestDynamicNeedsFreshRateAndOpenMarket(t *testing.T) {
	ctx := context.Background()
	req := QuoteRequest{CustomerUUID: "cust-none", Metal: Gold, AmountPaise: 100_000}
	cases := []struct {
		name   string
		mutate func(*Service, *fakeStore, *fakeRates)
		want   error
	}{
		{"fresh rate and open market", func(*Service, *fakeStore, *fakeRates) {}, nil},
		{"rate exactly at max age", func(_ *Service, _ *fakeStore, r *fakeRates) {
			r.vendor[Gold] = VendorRate{7_500_000, t0.Add(-30 * time.Second)}
		}, nil},
		{"rate one second too old", func(_ *Service, _ *fakeStore, r *fakeRates) {
			r.vendor[Gold] = VendorRate{7_500_000, t0.Add(-31 * time.Second)}
		}, ErrStaleRate},
		{"custom max age allows older", func(s *Service, _ *fakeStore, r *fakeRates) {
			s.MaxRateAge = time.Minute
			r.vendor[Gold] = VendorRate{7_500_000, t0.Add(-50 * time.Second)}
		}, nil},
		{"no rate cached", func(_ *Service, _ *fakeStore, r *fakeRates) { delete(r.vendor, Gold) }, ErrRatesUnavailable},
		{"market state missing means the rate service is down", func(_ *Service, _ *fakeStore, r *fakeRates) { r.hasMarket = false }, ErrRatesUnavailable},
		{"cache error", func(_ *Service, _ *fakeStore, r *fakeRates) { r.err = errors.New("redis down") }, errAny},
		{"market closed", func(_ *Service, _ *fakeStore, r *fakeRates) { r.market = MarketState{Open: false, Reason: "weekend"} }, ErrMarketClosed},
		{"market closed, weekend trading, last rate used", func(_ *Service, s *fakeStore, r *fakeRates) {
			r.market = MarketState{Open: false, Reason: "weekend"}
			g := s.settings[Gold]
			g.WeekendTrading = true
			s.settings[Gold] = g
			r.vendor[Gold] = VendorRate{7_500_000, t0.Add(-40 * time.Hour)}
		}, nil},
		{"weekend trading but rate older than four days", func(_ *Service, s *fakeStore, r *fakeRates) {
			r.market = MarketState{Open: false, Reason: "holiday"}
			g := s.settings[Gold]
			g.WeekendTrading = true
			s.settings[Gold] = g
			r.vendor[Gold] = VendorRate{7_500_000, t0.Add(-97 * time.Hour)}
		}, ErrStaleRate},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			svc, st, rt, _ := newSvc(t)
			c.mutate(svc, st, rt)
			_, err := svc.CreateQuote(ctx, req)
			if c.want == errAny {
				if err == nil {
					t.Fatal("expected an error")
				}
				if IsClientError(err) {
					t.Fatalf("a cache fault is not the customer's doing: %v", err)
				}
				return
			}
			if !errors.Is(err, c.want) {
				t.Fatalf("got %v want %v", err, c.want)
			}
		})
	}
}

var errAny = errors.New("any")

func TestFixedModeIgnoresMarketAndVendor(t *testing.T) {
	svc, _, rt, _ := newSvc(t)
	rt.market = MarketState{Open: false, Reason: "weekend"}
	rt.hasMarket = false
	rt.vendor = nil
	rt.err = errors.New("redis down") // must not even be consulted
	q, err := svc.CreateQuote(context.Background(), QuoteRequest{CustomerUUID: "cust-none", Metal: Silver, AmountPaise: 9_000})
	if err != nil {
		t.Fatal(err)
	}
	if q.Breakdown.Mode != Fixed || q.Breakdown.FinalRatePaiseG != 9_000 || q.QuantityMg != 1000 {
		t.Fatalf("%+v", q)
	}
	if q.MarginType != MarginNone || q.MarginValue != 0 || q.GSTBps != 0 {
		t.Fatalf("fixed quote kept dynamic parameters: %+v", q)
	}
}

func TestQuoteRecomputedFromCurrentSettings(t *testing.T) {
	// The server prices every quote itself: a new vendor rate or margin changes the next quote.
	svc, st, rt, _ := newSvc(t)
	ctx := context.Background()
	a, _ := svc.CreateQuote(ctx, QuoteRequest{CustomerUUID: "cust-none", Metal: Gold, QuantityMg: 100})
	rt.vendor[Gold] = VendorRate{7_600_000, t0.Add(-time.Second)}
	b, _ := svc.CreateQuote(ctx, QuoteRequest{CustomerUUID: "cust-none", Metal: Gold, QuantityMg: 100})
	if b.Breakdown.FinalRatePaiseG <= a.Breakdown.FinalRatePaiseG {
		t.Fatalf("rate did not move: %d -> %d", a.Breakdown.FinalRatePaiseG, b.Breakdown.FinalRatePaiseG)
	}
	g := st.settings[Gold]
	g.MarginValue = 0
	st.settings[Gold] = g
	c, _ := svc.CreateQuote(ctx, QuoteRequest{CustomerUUID: "cust-none", Metal: Gold, QuantityMg: 100})
	if c.Breakdown.MarginPaiseG != 0 {
		t.Fatalf("margin not reapplied: %+v", c.Breakdown)
	}
	// The earlier quote still holds the price it was locked at.
	old, err := svc.GetQuote(ctx, "cust-none", a.UUID)
	if err != nil || old.Breakdown.FinalRatePaiseG != a.Breakdown.FinalRatePaiseG {
		t.Fatalf("locked quote changed: %+v %v", old, err)
	}
}

func TestPrices(t *testing.T) {
	svc, _, rt, _ := newSvc(t)
	ctx := context.Background()
	p, err := svc.Prices(ctx)
	if err != nil || len(p) != 2 {
		t.Fatalf("%v %v", p, err)
	}
	if p[0].Metal != Gold || p[0].Err != nil || p[0].Breakdown.FinalRatePaiseG != 7_879_500 {
		t.Fatalf("gold %+v", p[0])
	}
	if p[1].Metal != Silver || p[1].Breakdown.FinalRatePaiseG != 9_000 {
		t.Fatalf("silver %+v", p[1])
	}
	// Market closes: dynamic gold is unavailable, fixed silver still trades. One bad metal does not fail the call.
	rt.market = MarketState{Open: false, Reason: "weekend"}
	p, err = svc.Prices(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(p[0].Err, ErrMarketClosed) || p[1].Err != nil {
		t.Fatalf("%+v", p)
	}
}

func TestGetQuoteExpiredHelper(t *testing.T) {
	q := Quote{CreatedAt: t0, ExpiresAt: t0.Add(150 * time.Second)}
	if q.Expired(t0.Add(149*time.Second)) || !q.Expired(t0.Add(150*time.Second)) {
		t.Fatal("boundary")
	}
}

// A dynamic setting with no margin must not record a stale margin value on the quote.
func TestDynamicMarginNoneRecordsZeroMarginValue(t *testing.T) {
	svc, st, _, _ := newSvc(t)
	g := st.settings[Gold]
	g.MarginType, g.MarginValue = MarginNone, 777
	st.settings[Gold] = g
	q, err := svc.CreateQuote(context.Background(), QuoteRequest{CustomerUUID: "cust-none", Metal: Gold, AmountPaise: 1_000_000})
	if err != nil {
		t.Fatal(err)
	}
	if q.MarginType != MarginNone || q.MarginValue != 0 || q.Breakdown.MarginPaiseG != 0 {
		t.Fatalf("%+v", q)
	}
}

// An enormous quantity at a high final rate is refused cleanly, not as a wrapped negative amount.
func TestQuoteHugeQuantityIsTooLargeNotBelowMinimum(t *testing.T) {
	svc, st, rt, _ := newSvc(t)
	// Vendor rate at the cap, +1000% margin and +100% GST: a final rate of 2.2e9 paise a gram.
	st.settings[Gold] = Settings{Metal: Gold, Mode: Dynamic, MarginType: MarginPercent, MarginValue: maxMarginBps,
		GSTEnabled: true, GSTBps: 10_000}
	rt.vendor[Gold] = VendorRate{maxRatePaiseG, t0.Add(-time.Second)}
	_, err := svc.CreateQuote(context.Background(), QuoteRequest{CustomerUUID: "cust-none", Metal: Gold, QuantityMg: maxQuantityMg})
	if !errors.Is(err, ErrTooLarge) {
		t.Fatalf("got %v, want ErrTooLarge", err)
	}
}
