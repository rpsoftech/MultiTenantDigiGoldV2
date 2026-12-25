package rates

import (
	"encoding/json"
	"testing"
	"time"
)

// These rows are the same cases as the API pricing table (apps/api/internal/pricing). The two formulas must agree,
// because the socket shows what the API will later quote.
func TestDisplayMatchesAPIPricing(t *testing.T) {
	cases := []struct {
		name string
		s    settings
		base int64
		want int64
	}{
		{"no margin no gst", settings{Mode: "dynamic", MarginType: "none"}, 7_500_000, 7_500_000},
		{"fixed margin", settings{Mode: "dynamic", MarginType: "fixed_amount", MarginVal: 50_000}, 7_500_000, 7_550_000},
		{"percent margin", settings{Mode: "dynamic", MarginType: "percent", MarginVal: 200}, 7_500_000, 7_650_000},
		{"gst only", settings{Mode: "dynamic", MarginType: "none", GST: true, GSTBps: 300}, 7_500_000, 7_725_000},
		{"fixed margin plus gst", settings{Mode: "dynamic", MarginType: "fixed_amount", MarginVal: 50_000, GST: true, GSTBps: 300}, 7_500_000, 7_776_500},
		{"percent margin plus gst", settings{Mode: "dynamic", MarginType: "percent", MarginVal: 200, GST: true, GSTBps: 300}, 7_500_000, 7_879_500},
		{"silver gst rounds up", settings{Mode: "dynamic", MarginType: "percent", MarginVal: 250, GST: true, GSTBps: 300}, 9_000, 9_502},
		{"percent half rounds up", settings{Mode: "dynamic", MarginType: "percent", MarginVal: 25}, 1_000, 1_003},
		{"gst half rounds up", settings{Mode: "dynamic", MarginType: "none", GST: true, GSTBps: 300}, 1_050, 1_082},
		{"gst disabled", settings{Mode: "dynamic", MarginType: "none", GSTBps: 300}, 7_500_000, 7_500_000},
		{"fixed with gst", settings{Mode: "fixed", FixedRate: 7_400_000, GST: true, GSTBps: 300}, 0, 7_622_000},
		{"fixed ignores vendor and margin", settings{Mode: "fixed", FixedRate: 7_400_000, MarginType: "percent", MarginVal: 500}, 7_999_999, 7_400_000},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := computeDisplay(c.s, c.base).RatePaiseG; got != c.want {
				t.Fatalf("got %d want %d", got, c.want)
			}
		})
	}
	if got := computeDisplay(settings{Mode: "fixed", FixedRate: 7_400_000, GST: true, GSTBps: 300}, 0); got.Mode != "fixed" || got.RatePaiseG != 7_622_000 {
		t.Fatalf("fixed with gst: %+v", got)
	}
}

// The API reads these exact keys. Changing a tag here breaks pricing, so pin the shape.
func TestCacheShapeMatchesWhatTheAPIReads(t *testing.T) {
	at := time.Date(2026, 12, 7, 6, 30, 0, 0, time.UTC)
	b, _ := json.Marshal(Rate{Gold, 7_500_000, at})
	var got map[string]any
	_ = json.Unmarshal(b, &got)
	if got["metal"] != "gold" || got["rate_paise_g"].(float64) != 7_500_000 || got["as_of"] != "2026-12-07T06:30:00Z" || len(got) != 3 {
		t.Fatalf("rate json: %s", b)
	}
	b, _ = json.Marshal(Market{Open: true, Reason: "open", UpdatedAt: at})
	got = map[string]any{}
	_ = json.Unmarshal(b, &got)
	if got["open"] != true || got["reason"] != "open" {
		t.Fatalf("market json: %s", b)
	}
	if KeyRatePrefix != "rates:latest:" || KeyMarket != "rates:market" {
		t.Fatal("redis keys changed")
	}
}
