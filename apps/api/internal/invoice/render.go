package invoice

import (
	"fmt"
	"strings"
	"time"
)

func istDate(t time.Time) string     { return t.In(IST).Format("02 Jan 2006") }
func istDateTime(t time.Time) string { return t.In(IST).Format("02 Jan 2006 15:04 MST") }

func kv(label, value string) string { return fmt.Sprintf("%-14s %s", label, value) }

// RenderInvoice draws an invoice or credit note as a PDF. The same document always gives the same bytes.
func RenderInvoice(in Invoice) []byte {
	var d pdfDoc
	title := "TAX INVOICE"
	if in.Kind == KindCreditNote {
		title = "CREDIT NOTE"
	}
	d.add(title)
	d.add(rule())
	d.add(kv("Number:", in.Number))
	if in.Kind == KindCreditNote && in.OriginalNumber != "" {
		d.add(kv("Against:", "Tax invoice "+in.OriginalNumber))
	}
	d.add(kv("Date:", istDate(in.IssuedAt)))
	d.add(kv("Supply date:", istDate(in.SupplyAt)))
	d.add(kv("Fin. year:", FiscalYearLabel(in.FiscalYear)))
	d.add("")
	d.add("SOLD BY")
	d.add(in.SellerName)
	for _, l := range wrap(in.SellerAddress, 80) {
		d.add(l)
	}
	d.add(kv("GSTIN:", in.SellerGSTIN) + "   State code: " + in.SellerStateCode)
	d.add("")
	d.add("BILLED TO")
	d.add(in.BuyerName)
	for _, l := range wrap(in.BuyerAddress, 80) {
		d.add(l)
	}
	d.add("")
	d.add(rule())
	d.add(fmt.Sprintf("%-26s %-5s %12s %14s %16s", "Item", "HSN", "Weight (g)", "Rate (Rs/g)", "Value (Rs)"))
	d.add(rule())
	d.add(fmt.Sprintf("%-26s %-5s %12s %14s %16s", metalTitle(in.Metal)+" (digital)", in.HSN, Grams(in.QuantityMg), Rupees(in.RatePaiseG), Rupees(in.GrossPaise)))
	d.add(rule())
	row := func(label string, paise int64) { d.add(fmt.Sprintf("%-60s %16s", label, Rupees(paise))) }
	row("Value including GST", in.GrossPaise)
	if in.DiscountPaise > 0 {
		row("Discount", -in.DiscountPaise)
	}
	row("Total", in.TotalPaise)
	d.add("")
	d.add("TAX (included in the total)")
	row("Taxable value", in.Tax.TaxablePaise)
	if in.Tax.IGSTPaise > 0 {
		row(fmt.Sprintf("IGST @ %s%%", bpsText(in.GSTBps)), in.Tax.IGSTPaise)
	} else {
		row(fmt.Sprintf("CGST @ %s%%", bpsText(in.GSTBps/2)), in.Tax.CGSTPaise)
		row(fmt.Sprintf("SGST @ %s%%", bpsText(in.GSTBps-in.GSTBps/2)), in.Tax.SGSTPaise)
	}
	d.add(rule())
	d.add("Digital metal is held in the customer's wallet; this document records the purchase.")
	return d.bytes()
}

// bpsText writes basis points as a percentage: 150 is "1.5".
func bpsText(bps int32) string {
	s := fmt.Sprintf("%d.%02d", bps/100, bps%100)
	s = strings.TrimRight(s, "0")
	return strings.TrimSuffix(s, ".")
}

// RenderStatement draws a monthly statement as a PDF.
func RenderStatement(st Statement) []byte {
	var d pdfDoc
	d.add("ACCOUNT STATEMENT " + st.Month)
	d.add(rule())
	if st.SellerName != "" {
		d.add(kv("Shop:", st.SellerName))
	}
	d.add(kv("Customer:", st.BuyerName))
	d.add(kv("Period:", istDate(st.WindowStart)+" to "+istDate(st.WindowEnd.Add(-time.Second))))
	d.add(kv("Issued:", istDateTime(st.IssuedAt)))
	d.add("")
	d.add(fmt.Sprintf("%-8s %14s %14s %14s %14s", "Metal (g)", "Opening", "Credits", "Debits", "Closing"))
	for _, m := range []struct {
		name string
		t    MetalTotals
	}{{"Gold", st.Gold}, {"Silver", st.Silver}} {
		d.add(fmt.Sprintf("%-9s %14s %14s %14s %14s", m.name, Grams(m.t.OpeningMg), Grams(m.t.CreditMg), Grams(m.t.DebitMg), Grams(m.t.ClosingMg)))
	}
	d.add("")
	d.add(rule())
	d.add(fmt.Sprintf("%-17s %-12s %-6s %12s %12s %14s", "Date", "Type", "Metal", "Grams", "Rs", "Balance (g)"))
	d.add(rule())
	for _, l := range st.Lines {
		d.add(fmt.Sprintf("%-17s %-12s %-6s %12s %12s %14s", istDateTime(l.OccurredAt)[:17], strings.ReplaceAll(l.Type, "_", " "), l.Metal, Grams(l.QuantityMg), lineRupees(l.AmountPaise), Grams(l.BalanceMg)))
	}
	if len(st.Lines) == 0 {
		d.add("No movements in this month.")
	}
	d.add(rule())
	return d.bytes()
}

// metalTitle writes a metal name with a capital: gold is Gold. An empty name stays empty.
func metalTitle(m string) string {
	if m == "" {
		return ""
	}
	return strings.ToUpper(m[:1]) + m[1:]
}

// lineRupees is the money column of a statement line. A withdrawal is a weight and has none.
func lineRupees(paise int64) string {
	if paise == 0 {
		return ""
	}
	return Rupees(paise)
}
