package pricing

import (
	"errors"
	"math"
	"testing"
)

func dyn(m Metal, mt MarginType, mv int64, gst bool, bps int64) Settings {
	return Settings{Metal: m, Mode: Dynamic, MarginType: mt, MarginValue: mv, GSTEnabled: gst, GSTBps: bps}
}

func fixed(m Metal, rate int64, mt MarginType, mv int64, gst bool, bps int64) Settings {
	return Settings{Metal: m, Mode: Fixed, FixedRatePaiseG: rate, MarginType: mt, MarginValue: mv, GSTEnabled: gst, GSTBps: bps}
}

func TestComputeTable(t *testing.T) {
	cases := []struct {
		name                     string
		s                        Settings
		vendor                   int64
		base, margin, gst, final int64
	}{
		// dynamic gold at Rs 75,000 a gram
		{"dynamic no margin no gst", dyn(Gold, MarginNone, 0, false, 0), 7_500_000, 7_500_000, 0, 0, 7_500_000},
		{"dynamic fixed margin", dyn(Gold, MarginFixedAmount, 50_000, false, 0), 7_500_000, 7_500_000, 50_000, 0, 7_550_000},
		{"dynamic percent margin 2%", dyn(Gold, MarginPercent, 200, false, 0), 7_500_000, 7_500_000, 150_000, 0, 7_650_000},
		{"dynamic gst only", dyn(Gold, MarginNone, 0, true, 300), 7_500_000, 7_500_000, 0, 225_000, 7_725_000},
		{"dynamic fixed margin plus gst on the sum", dyn(Gold, MarginFixedAmount, 50_000, true, 300), 7_500_000, 7_500_000, 50_000, 226_500, 7_776_500},
		{"dynamic percent margin plus gst on the sum", dyn(Gold, MarginPercent, 200, true, 300), 7_500_000, 7_500_000, 150_000, 229_500, 7_879_500},
		{"gst configured but disabled", dyn(Gold, MarginNone, 0, false, 300), 7_500_000, 7_500_000, 0, 0, 7_500_000},
		{"gst enabled at zero percent", dyn(Gold, MarginNone, 0, true, 0), 7_500_000, 7_500_000, 0, 0, 7_500_000},
		{"margin type none ignores a stale value", dyn(Gold, MarginNone, 999, false, 0), 7_500_000, 7_500_000, 0, 0, 7_500_000},
		// dynamic silver
		{"silver percent 2.5% then gst rounds up", dyn(Silver, MarginPercent, 250, true, 300), 9_000, 9_000, 225, 277, 9_502},
		{"silver fixed margin and gst exact", dyn(Silver, MarginFixedAmount, 100, true, 300), 9_000, 9_000, 100, 273, 9_373},
		// rounding, half up
		{"percent exact half rounds up", dyn(Gold, MarginPercent, 25, false, 0), 1_000, 1_000, 3, 0, 1_003},        // 2.5 -> 3
		{"percent just below half rounds down", dyn(Gold, MarginPercent, 50, false, 0), 1_009, 1_009, 5, 0, 1_014}, // 5.045 -> 5
		{"percent just above half rounds up", dyn(Gold, MarginPercent, 50, false, 0), 1_101, 1_101, 6, 0, 1_107},   // 5.505 -> 6
		{"gst exact half rounds up", dyn(Gold, MarginNone, 0, true, 300), 1_050, 1_050, 0, 32, 1_082},              // 31.5 -> 32
		{"gst below half rounds down", dyn(Gold, MarginNone, 0, true, 300), 1_048, 1_048, 0, 31, 1_079},            // 31.44 -> 31
		{"tiny margin rounds to zero", dyn(Gold, MarginPercent, 1, false, 0), 1_000, 1_000, 0, 0, 1_000},
		// fixed mode: tenant price, vendor rate and margin never apply
		{"fixed plain", fixed(Gold, 7_400_000, MarginNone, 0, false, 0), 7_999_999, 7_400_000, 0, 0, 7_400_000},
		{"fixed ignores vendor rate", fixed(Gold, 7_400_000, MarginNone, 0, false, 0), 0, 7_400_000, 0, 0, 7_400_000},
		{"fixed ignores fixed margin", fixed(Gold, 7_400_000, MarginFixedAmount, 50_000, false, 0), 7_500_000, 7_400_000, 0, 0, 7_400_000},
		{"fixed ignores percent margin", fixed(Gold, 7_400_000, MarginPercent, 500, false, 0), 7_500_000, 7_400_000, 0, 0, 7_400_000},
		{"fixed with gst", fixed(Gold, 7_400_000, MarginNone, 0, true, 300), 0, 7_400_000, 0, 222_000, 7_622_000},
		{"fixed silver with gst", fixed(Silver, 8_800, MarginNone, 0, true, 300), 0, 8_800, 0, 264, 9_064},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			b, err := Compute(c.s, c.vendor)
			if err != nil {
				t.Fatal(err)
			}
			if b.BaseRatePaiseG != c.base || b.MarginPaiseG != c.margin || b.GSTPaiseG != c.gst || b.FinalRatePaiseG != c.final {
				t.Fatalf("got base=%d margin=%d gst=%d final=%d; want %d %d %d %d",
					b.BaseRatePaiseG, b.MarginPaiseG, b.GSTPaiseG, b.FinalRatePaiseG, c.base, c.margin, c.gst, c.final)
			}
			if b.Mode != c.s.Mode {
				t.Fatalf("mode %s", b.Mode)
			}
		})
	}
}

// Every combination of mode, margin type, GST and metal, at several rates, must add up exactly.
func TestComputeEveryCombinationAddsUp(t *testing.T) {
	rates := []int64{1, 7, 999, 9_000, 7_500_000, 7_500_001, maxRatePaiseG}
	margins := map[MarginType][]int64{MarginNone: {0}, MarginFixedAmount: {0, 1, 50_000}, MarginPercent: {0, 1, 25, 200, 10_000, maxMarginBps}}
	n := 0
	for _, metal := range []Metal{Gold, Silver} {
		for _, mode := range []Mode{Dynamic, Fixed} {
			for mt, values := range margins {
				for _, mv := range values {
					for _, gst := range []bool{false, true} {
						for _, bps := range []int64{0, 300, 10_000} {
							for _, r := range rates {
								s := Settings{Metal: metal, Mode: mode, MarginType: mt, MarginValue: mv, GSTEnabled: gst, GSTBps: bps}
								if mode == Fixed {
									s.FixedRatePaiseG = r
								}
								if mt == MarginFixedAmount && mv > maxRatePaiseG {
									continue
								}
								// percent of a huge rate at 1000% would overflow the vendor cap; skip impossible mixes
								if mt == MarginPercent && mv == maxMarginBps && r == maxRatePaiseG && mode == Dynamic {
									continue
								}
								b, err := Compute(s, r)
								if err != nil {
									t.Fatalf("%+v rate %d: %v", s, r, err)
								}
								if b.FinalRatePaiseG != b.BaseRatePaiseG+b.MarginPaiseG+b.GSTPaiseG {
									t.Fatalf("does not add up: %+v", b)
								}
								if b.MarginPaiseG < 0 || b.GSTPaiseG < 0 || b.FinalRatePaiseG < b.BaseRatePaiseG {
									t.Fatalf("negative part: %+v", b)
								}
								if !gst && b.GSTPaiseG != 0 {
									t.Fatalf("gst charged while disabled: %+v", b)
								}
								if mode == Fixed && (b.MarginPaiseG != 0 || b.BaseRatePaiseG != r) {
									t.Fatalf("fixed mode used margin or vendor: %+v", b)
								}
								n++
							}
						}
					}
				}
			}
		}
	}
	if n < 1000 {
		t.Fatalf("only %d combinations ran", n)
	}
}

func TestComputeMonotonic(t *testing.T) {
	s := dyn(Gold, MarginPercent, 137, true, 300)
	prev := int64(0)
	for r := int64(1); r < 5000; r++ {
		b, err := Compute(s, r)
		if err != nil {
			t.Fatal(err)
		}
		if b.FinalRatePaiseG < prev {
			t.Fatalf("price fell as the vendor rate rose at %d", r)
		}
		prev = b.FinalRatePaiseG
	}
}

func TestComputeErrors(t *testing.T) {
	cases := []struct {
		name   string
		s      Settings
		vendor int64
		want   error
	}{
		{"dynamic needs a vendor rate", dyn(Gold, MarginNone, 0, false, 0), 0, ErrRatesUnavailable},
		{"negative vendor rate", dyn(Gold, MarginNone, 0, false, 0), -1, ErrRatesUnavailable},
		{"absurd vendor rate", dyn(Gold, MarginNone, 0, false, 0), maxRatePaiseG + 1, ErrRatesUnavailable},
		{"unknown metal", Settings{Metal: "tin", Mode: Dynamic, MarginType: MarginNone}, 100, ErrBadSettings},
		{"unknown mode", Settings{Metal: Gold, Mode: "auction", MarginType: MarginNone}, 100, ErrBadSettings},
		{"fixed without a rate", fixed(Gold, 0, MarginNone, 0, false, 0), 100, ErrBadSettings},
		{"fixed rate too high", fixed(Gold, maxRatePaiseG+1, MarginNone, 0, false, 0), 100, ErrBadSettings},
		{"unknown margin type", dyn(Gold, "bonus", 1, false, 0), 100, ErrBadSettings},
		{"negative margin", dyn(Gold, MarginFixedAmount, -1, false, 0), 100, ErrBadSettings},
		{"percent margin above cap", dyn(Gold, MarginPercent, maxMarginBps+1, false, 0), 100, ErrBadSettings},
		{"fixed margin above cap", dyn(Gold, MarginFixedAmount, maxRatePaiseG+1, false, 0), 100, ErrBadSettings},
		{"gst above 100%", dyn(Gold, MarginNone, 0, true, 10_001), 100, ErrBadSettings},
		{"negative gst", dyn(Gold, MarginNone, 0, true, -1), 100, ErrBadSettings},
		{"negative minimum", Settings{Metal: Gold, Mode: Dynamic, MarginType: MarginNone, MinPurchasePaise: -1}, 100, ErrBadSettings},
		{"negative limit", Settings{Metal: Gold, Mode: Dynamic, MarginType: MarginNone, MaxTxnNoKYCPaise: -1}, 100, ErrBadSettings},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := Compute(c.s, c.vendor); !errors.Is(err, c.want) {
				t.Fatalf("got %v want %v", err, c.want)
			}
		})
	}
}

func TestQuantityForAmount(t *testing.T) {
	cases := []struct {
		name         string
		amount, rate int64
		want         int64
		err          error
	}{
		{"rounds down", 1_000_000, 7_500_000, 133, nil}, // 133.33 mg
		{"exact", 7_500_000, 7_500_000, 1000, nil},
		{"one rupee of silver", 100, 9_000, 11, nil}, // 11.1 mg
		{"one paisa below a milligram", 7_499, 7_500_000, 0, ErrTooSmall},
		{"exactly one milligram", 7_500, 7_500_000, 1, nil},
		{"huge", maxAmountPaise, 7_500_000, 133_333_333, nil},
		{"zero amount", 0, 100, 0, ErrBadRequest},
		{"negative amount", -1, 100, 0, ErrBadRequest},
		{"zero rate", 100, 0, 0, ErrBadRequest},
		{"too large", maxAmountPaise + 1, 100, 0, ErrTooLarge},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := QuantityForAmount(c.amount, c.rate)
			if !errors.Is(err, c.err) || got != c.want {
				t.Fatalf("got %d, %v want %d, %v", got, err, c.want, c.err)
			}
		})
	}
}

func TestAmountForQuantity(t *testing.T) {
	cases := []struct {
		name     string
		mg, rate int64
		want     int64
		err      error
	}{
		{"one gram", 1000, 7_500_000, 7_500_000, nil},
		{"rounds up", 1, 7_500_001, 7_501, nil},
		{"exact milligram", 1, 7_500_000, 7_500, nil},
		{"half gram silver", 500, 9_001, 4_501, nil}, // 4500.5 -> 4501
		{"max quantity at max rate", maxQuantityMg, maxRatePaiseG, 1_000_000_000_000_000, nil},
		{"zero", 0, 100, 0, ErrBadRequest},
		{"negative", -5, 100, 0, ErrBadRequest},
		{"too large", maxQuantityMg + 1, 100, 0, ErrTooLarge},
		// A final rate with margin and GST can exceed the vendor cap; the product must not wrap to a negative.
		{"overflow max quantity at huge final rate", maxQuantityMg, 2_200_000_000, 0, ErrTooLarge},
		{"overflow just above int64", math.MaxInt64/2_200_000_000 + 1, 2_200_000_000, 0, ErrTooLarge},
		{"largest quantity that still fits", (math.MaxInt64 - (mgPerGram - 1)) / 2_200_000_000, 2_200_000_000, -1, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := AmountForQuantity(c.mg, c.rate)
			if c.want == -1 { // any positive amount
				if err != nil || got <= 0 {
					t.Fatalf("got %d, %v want a positive amount", got, err)
				}
				return
			}
			if !errors.Is(err, c.err) || got != c.want {
				t.Fatalf("got %d, %v want %d, %v", got, err, c.want, c.err)
			}
		})
	}
}

// A customer asking for an amount must never receive more metal than they paid for, and one asking for metal must
// never pay less than it is worth.
func TestRoundingNeverFavoursTheCustomer(t *testing.T) {
	for _, rate := range []int64{1_000, 7_499, 9_001, 7_500_001, 12_345_678} {
		for amount := int64(rate/1000 + 1); amount < 5_000 && amount < rate*3; amount += 37 {
			mg, err := QuantityForAmount(amount, rate)
			if err != nil {
				continue
			}
			if mg*rate > amount*1000 {
				t.Fatalf("rate %d amount %d gave %d mg worth more than paid", rate, amount, mg)
			}
		}
		for mg := int64(1); mg < 3_000; mg += 41 {
			amount, err := AmountForQuantity(mg, rate)
			if err != nil {
				t.Fatal(err)
			}
			if amount*1000 < mg*rate {
				t.Fatalf("rate %d mg %d charged %d, under worth", rate, mg, amount)
			}
		}
	}
}

func TestCheckLimits(t *testing.T) {
	s := Settings{MinPurchasePaise: 10_000, MaxTxnNoKYCPaise: 5_000_000, MaxTxnFullKYCPaise: 20_000_000}
	unlimited := Settings{MinPurchasePaise: 0}
	capped := Settings{MaxTxnNoKYCPaise: 100, MaxTxnFullKYCPaise: 100}
	noKycOnly := Settings{MaxTxnNoKYCPaise: 100} // full KYC unlimited
	cases := []struct {
		name   string
		s      Settings
		tier   KYCTier
		amount int64
		want   error
	}{
		{"at minimum", s, KYCNone, 10_000, nil},
		{"below minimum", s, KYCNone, 9_999, ErrBelowMinimum},
		{"below minimum with full kyc", s, KYCFull, 9_999, ErrBelowMinimum},
		{"no kyc at limit", s, KYCNone, 5_000_000, nil},
		{"no kyc one paisa over asks for kyc", s, KYCNone, 5_000_001, ErrKYCRequired},
		{"no kyc far over the full limit", s, KYCNone, 20_000_001, ErrOverLimit},
		{"no kyc at the full limit asks for kyc", s, KYCNone, 20_000_000, ErrKYCRequired},
		{"full kyc above the no kyc limit", s, KYCFull, 5_000_001, nil},
		{"full kyc at limit", s, KYCFull, 20_000_000, nil},
		{"full kyc over limit", s, KYCFull, 20_000_001, ErrOverLimit},
		{"unknown tier is treated as no kyc", s, "pending", 5_000_001, ErrKYCRequired},
		{"empty tier is treated as no kyc", s, "", 5_000_001, ErrKYCRequired},
		{"zero means no limit", unlimited, KYCNone, 999_999_999_999, nil},
		{"same limit for both tiers", capped, KYCNone, 101, ErrOverLimit},
		{"full kyc unlimited, none capped: kyc fixes it", noKycOnly, KYCNone, 101, ErrKYCRequired},
		{"full kyc unlimited", noKycOnly, KYCFull, 999_999_999, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := CheckLimits(c.s, c.tier, c.amount); !errors.Is(err, c.want) {
				t.Fatalf("got %v want %v", err, c.want)
			}
		})
	}
}

func TestSettingsValidateAcceptsGoodSettings(t *testing.T) {
	good := []Settings{
		dyn(Gold, MarginNone, 0, false, 0),
		dyn(Silver, MarginPercent, maxMarginBps, true, 10_000),
		fixed(Gold, 1, MarginNone, 0, false, 0),
		fixed(Silver, maxRatePaiseG, MarginNone, 0, true, 300),
	}
	for i, s := range good {
		if err := s.Validate(); err != nil {
			t.Fatalf("%d: %v", i, err)
		}
	}
}
