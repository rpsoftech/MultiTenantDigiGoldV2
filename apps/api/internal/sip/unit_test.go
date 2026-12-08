package sip

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
)

func TestRegistry(t *testing.T) {
	r := NewRegistry()
	if err := r.Register(&Fake{ProviderName: "razorpay"}); err != nil {
		t.Fatal(err)
	}
	if err := r.Register(&Fake{ProviderName: "razorpay"}); err == nil {
		t.Fatal("a provider was registered twice")
	}
	for _, bad := range []string{"Razorpay", "1pay", "pay-x", "pay x"} {
		if err := r.Register(&Fake{ProviderName: bad}); err == nil {
			t.Errorf("name %q accepted", bad)
		}
	}
	if _, err := r.Get("razorpay"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Get("other"); !errors.Is(err, ErrUnknownProvider) {
		t.Fatalf("unknown: %v", err)
	}
	if got := r.Names(); len(got) != 1 || got[0] != "razorpay" {
		t.Fatalf("names: %v", got)
	}
}

func TestFakeAnswersOncePerKey(t *testing.T) {
	ctx := context.Background()
	f := &Fake{}
	a, err := f.Charge(ctx, ChargeRequest{Key: "k1", MandateRef: "m", AmountPaise: 100})
	if err != nil || a.Status != ChargeSucceeded || a.ProviderPaymentID == "" {
		t.Fatalf("first: %+v %v", a, err)
	}
	b, _ := f.Charge(ctx, ChargeRequest{Key: "k1", MandateRef: "m", AmountPaise: 100})
	if b != a {
		t.Fatalf("a repeat answered differently: %+v then %+v", a, b)
	}
	c, _ := f.Charge(ctx, ChargeRequest{Key: "k2", MandateRef: "m", AmountPaise: 100})
	if c.ProviderPaymentID == a.ProviderPaymentID {
		t.Fatal("two keys got one payment id")
	}
	if f.Collected() != 2 || len(f.Calls()) != 3 {
		t.Fatalf("%d collected, %d calls", f.Collected(), len(f.Calls()))
	}
	// A pending answer is not final; a refund repeats safely.
	n := 0
	f.Script = func(ChargeRequest, int) (ChargeResult, error) {
		n++
		if n == 1 {
			return ChargeResult{Status: ChargePending}, nil
		}
		return ChargeResult{Status: ChargeFailed, FailureCode: "declined"}, nil
	}
	if r, _ := f.Charge(ctx, ChargeRequest{Key: "k3"}); r.Status != ChargePending {
		t.Fatalf("pending: %+v", r)
	}
	if r, _ := f.Charge(ctx, ChargeRequest{Key: "k3"}); r.Status != ChargeFailed {
		t.Fatalf("settled: %+v", r)
	}
	if r, _ := f.Charge(ctx, ChargeRequest{Key: "k3"}); r.Status != ChargeFailed || n != 2 {
		t.Fatalf("repeat after settling asked the script again: %+v n=%d", r, n)
	}
	for i := 0; i < 3; i++ {
		if err := f.Refund(ctx, RefundRequest{Key: "r1", ProviderPaymentID: a.ProviderPaymentID, AmountPaise: 100}); err != nil {
			t.Fatal(err)
		}
	}
	if len(f.Refunds()) != 1 {
		t.Fatalf("%d refunds", len(f.Refunds()))
	}
}

func TestCleanCode(t *testing.T) {
	for in, want := range map[string]string{
		"insufficient_funds":    "insufficient_funds",
		"E01":                   "payment_failed", // upper case is not a machine code in this system
		"":                      "payment_failed",
		"card 4111":             "payment_failed",
		strings.Repeat("a", 41): "payment_failed",
		strings.Repeat("a", 40): strings.Repeat("a", 40),
	} {
		if got := cleanCode(in); got != want {
			t.Errorf("cleanCode(%q) = %q, want %q", in, got, want)
		}
	}
}

type fakeRates struct {
	st  pricing.MarketState
	ok  bool
	err error
}

func (f fakeRates) Vendor(context.Context, pricing.Metal) (pricing.VendorRate, bool, error) {
	return pricing.VendorRate{}, false, nil
}
func (f fakeRates) Market(context.Context) (pricing.MarketState, bool, error) {
	return f.st, f.ok, f.err
}

func TestMarketCalendar(t *testing.T) {
	ctx := context.Background()
	monday := time.Date(2026, 12, 7, 5, 0, 0, 0, time.UTC) // 10:30 in India
	cal := func(r fakeRates) MarketCalendar {
		return MarketCalendar{Rates: r, Now: func() time.Time { return monday }}
	}

	cases := []struct {
		name          string
		r             fakeRates
		at            time.Time
		holiday, know bool
		wantErr       bool
	}{
		{"holiday today", fakeRates{st: pricing.MarketState{Reason: "holiday"}, ok: true}, monday, true, true, false},
		{"open today", fakeRates{st: pricing.MarketState{Open: true, Reason: "open"}, ok: true}, monday, false, true, false},
		{"after hours is no holiday", fakeRates{st: pricing.MarketState{Reason: "after_hours"}, ok: true}, monday, false, true, false},
		{"weekend is no holiday", fakeRates{st: pricing.MarketState{Reason: "weekend"}, ok: true}, monday, false, true, false},
		{"state missing", fakeRates{ok: false}, monday, false, false, false},
		{"redis error", fakeRates{err: errors.New("down")}, monday, false, false, true},
		// The state describes now only: another day is unknown, not "no holiday".
		{"yesterday", fakeRates{st: pricing.MarketState{Reason: "holiday"}, ok: true}, monday.Add(-24 * time.Hour), false, false, false},
		{"tomorrow", fakeRates{st: pricing.MarketState{Reason: "holiday"}, ok: true}, monday.Add(24 * time.Hour), false, false, false},
	}
	for _, c := range cases {
		h, k, err := cal(c.r).IsHoliday(ctx, c.at)
		if (err != nil) != c.wantErr || h != c.holiday || k != c.know {
			t.Errorf("%s: holiday=%v known=%v err=%v", c.name, h, k, err)
		}
	}
	// Near midnight India time the day is the Indian day, not the UTC day: 23:30 UTC is already the next day in India.
	late := time.Date(2026, 12, 7, 19, 0, 0, 0, time.UTC) // 00:30 on the 8th in India
	c := MarketCalendar{Rates: fakeRates{st: pricing.MarketState{Reason: "holiday"}, ok: true}, Now: func() time.Time { return late }}
	if _, known, _ := c.IsHoliday(ctx, time.Date(2026, 12, 7, 5, 0, 0, 0, time.UTC)); known {
		t.Error("the 7th was answered on the 8th")
	}
	if h, known, _ := c.IsHoliday(ctx, time.Date(2026, 12, 7, 18, 30, 0, 0, time.UTC)); !h || !known {
		t.Error("the 8th in India (18:30 UTC on the 7th) was not recognised as today")
	}
}

func TestFixedCalendarUsesIndianDay(t *testing.T) {
	cal := FixedCalendar{"2026-12-08": true}
	// 20:00 UTC on the 7th is 01:30 on the 8th in India.
	if h, k, _ := cal.IsHoliday(context.Background(), time.Date(2026, 12, 7, 20, 0, 0, 0, time.UTC)); !h || !k {
		t.Error("the Indian day was not used")
	}
	if h, _, _ := cal.IsHoliday(context.Background(), time.Date(2026, 12, 7, 5, 0, 0, 0, time.UTC)); h {
		t.Error("the 7th is no holiday")
	}
}

func TestNoticeTexts(t *testing.T) {
	for code, want := range map[string]string{
		ReasonFulfilmentFailed: "returned", reasonPricing: "not allowed", "insufficient_funds": "not enough balance",
		"mandate_revoked": "mandate revoked",
	} {
		if got := failureText(code); !strings.Contains(got, want) {
			t.Errorf("failureText(%q) = %q, want it to say %q", code, got, want)
		}
	}
	if !strings.Contains(cancelText(CancelFailedDebits), "three debits") || !strings.Contains(cancelText(CancelByCustomer), "you cancelled") {
		t.Error("cancel texts")
	}
}

func TestServiceNeedsItsParts(t *testing.T) {
	if _, err := New(nil, nil, nil, nil, nil, nil); err == nil {
		t.Fatal("New accepted nothing")
	}
}
