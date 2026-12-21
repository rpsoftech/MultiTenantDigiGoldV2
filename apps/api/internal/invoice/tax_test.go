package invoice

import (
	"strings"
	"testing"
	"time"
)

func TestSplitTaxAddsUpAndRoundsHalfUp(t *testing.T) {
	cases := []struct {
		total, bps int64
		want       Tax
	}{
		{103_000, 300, Tax{TaxablePaise: 100_000, CGSTPaise: 1_500, SGSTPaise: 1_500}},
		// 100 paise at 3%: taxable 97.087 rounds to 97, tax 3 splits 1 and 2 (the odd paise goes to SGST).
		{100, 300, Tax{TaxablePaise: 97, CGSTPaise: 1, SGSTPaise: 2}},
		{1, 300, Tax{TaxablePaise: 1}},
		{50_000, 0, Tax{TaxablePaise: 50_000}},
		{0, 300, Tax{}},
		// Half up: 10_300 / 1.03 is exactly 10_000; 3 / 1.5 = 2 exactly.
		{3, 5_000, Tax{TaxablePaise: 2, CGSTPaise: 0, SGSTPaise: 1}},
	}
	for _, c := range cases {
		got := SplitTax(c.total, c.bps)
		if got != c.want {
			t.Errorf("SplitTax(%d, %d) = %+v, want %+v", c.total, c.bps, got, c.want)
		}
	}
	// Whatever the amount, the parts add up to the total and CGST and SGST differ by at most one paise.
	for total := int64(0); total < 5_000; total += 7 {
		for _, bps := range []int64{0, 50, 300, 1_800, 10_000} {
			g := SplitTax(total, bps)
			if sum := g.TaxablePaise + g.CGSTPaise + g.SGSTPaise + g.IGSTPaise; sum != total {
				t.Fatalf("SplitTax(%d, %d) adds to %d", total, bps, sum)
			}
			if d := g.SGSTPaise - g.CGSTPaise; d < 0 || d > 1 {
				t.Fatalf("SplitTax(%d, %d) cgst %d sgst %d", total, bps, g.CGSTPaise, g.SGSTPaise)
			}
		}
	}
}

func TestFiscalYearFollowsIndiaTime(t *testing.T) {
	utc := func(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, time.UTC) }
	cases := []struct {
		at   time.Time
		want string
	}{
		{utc(2026, time.April, 1, 0, 0), "2627"},
		// 31 March 20:00 UTC is 1 April 01:30 in India: the new year already.
		{utc(2026, time.March, 31, 20, 0), "2627"},
		{utc(2026, time.March, 31, 18, 29), "2526"},
		{utc(2027, time.March, 31, 18, 29), "2627"},
		{utc(2027, time.March, 31, 18, 30), "2728"},
		{utc(2099, time.December, 31, 12, 0), "9900"},
	}
	for _, c := range cases {
		if got := FiscalYear(c.at); got != c.want {
			t.Errorf("FiscalYear(%s) = %s, want %s", c.at, got, c.want)
		}
	}
	if FiscalYearLabel("2627") != "2026-27" {
		t.Fatal(FiscalYearLabel("2627"))
	}
}

func TestNumberStaysWithinSixteenCharacters(t *testing.T) {
	if got := Number(KindInvoice, "ABC", "2627", 12); got != "ABC/2627/000012" {
		t.Fatal(got)
	}
	if got := Number(KindCreditNote, "ABC", "2627", 3); got != "ABCC/2627/000003" || len(got) > 16 {
		t.Fatal(got)
	}
	if got := Number(KindCreditNote, "ABC", "2627", 999_999); len(got) > 16 {
		t.Fatal(got)
	}
}

func TestHSN(t *testing.T) {
	if HSN("gold") != "7108" || HSN("silver") != "7106" {
		t.Fatal(HSN("gold"), HSN("silver"))
	}
}

func TestMonthWindowIsIndiaTime(t *testing.T) {
	m, err := ParseMonth("2026-09")
	if err != nil {
		t.Fatal(err)
	}
	if got := m.Start().UTC().Format(time.RFC3339); got != "2026-08-31T18:30:00Z" {
		t.Fatal(got)
	}
	if got := m.End().UTC().Format(time.RFC3339); got != "2026-09-30T18:30:00Z" {
		t.Fatal(got)
	}
	// December rolls into the next year.
	d, _ := ParseMonth("2026-12")
	if got := d.End().In(IST).Format("2006-01-02"); got != "2027-01-01" {
		t.Fatal(got)
	}
	for _, bad := range []string{"", "2026", "2026-13", "2026-9", "09-2026", "2026-09-01"} {
		if _, err := ParseMonth(bad); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func TestProfileValidation(t *testing.T) {
	ok := Profile{LegalName: "Shop A", GSTIN: "27ABCDE1234F1Z5", StateCode: "27", Address: "1 Main Road", InvoicePrefix: "SHA"}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	bad := map[string]func(p *Profile){
		"empty name":        func(p *Profile) { p.LegalName = "  " },
		"short gstin":       func(p *Profile) { p.GSTIN = "27ABCDE1234F1Z" },
		"lowercase gstin":   func(p *Profile) { p.GSTIN = "27abcde1234f1z5" },
		"no Z":              func(p *Profile) { p.GSTIN = "27ABCDE1234F1A5" },
		"state mismatch":    func(p *Profile) { p.StateCode = "29" },
		"no address":        func(p *Profile) { p.Address = "" },
		"long prefix":       func(p *Profile) { p.InvoicePrefix = "ABCD" },
		"lowercase prefix":  func(p *Profile) { p.InvoicePrefix = "ab" },
		"slash in prefix":   func(p *Profile) { p.InvoicePrefix = "A/B" },
		"empty prefix":      func(p *Profile) { p.InvoicePrefix = "" },
		"huge legal name":   func(p *Profile) { p.LegalName = strings.Repeat("x", 201) },
		"gstin with spaces": func(p *Profile) { p.GSTIN = "27ABCDE1234F1Z 5" },
	}
	for name, mutate := range bad {
		p := ok
		mutate(&p)
		if err := p.Validate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}
