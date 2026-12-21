package invoice

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestRupeesAndGrams(t *testing.T) {
	for in, want := range map[int64]string{0: "0.00", 5: "0.05", 100: "1.00", 99_999: "999.99", 100_000: "1,000.00", 12_345_678: "1,23,456.78",
		1_234_567_890: "1,23,45,678.90", -250: "-2.50"} {
		if got := Rupees(in); got != want {
			t.Errorf("Rupees(%d) = %s, want %s", in, got, want)
		}
	}
	for in, want := range map[int64]string{0: "0.000", 1: "0.001", 1000: "1.000", 12_345: "12.345", -500: "-0.500"} {
		if got := Grams(in); got != want {
			t.Errorf("Grams(%d) = %s, want %s", in, got, want)
		}
	}
	if bpsText(150) != "1.5" || bpsText(300) != "3" || bpsText(25) != "0.25" || bpsText(0) != "0" {
		t.Fatal(bpsText(150), bpsText(300), bpsText(25), bpsText(0))
	}
}

// checkPDF verifies the structure a viewer needs: header, the cross reference offsets and the trailer.
func checkPDF(t *testing.T, b []byte, pages int) {
	t.Helper()
	if !bytes.HasPrefix(b, []byte("%PDF-1.4\n")) || !bytes.HasSuffix(b, []byte("%%EOF\n")) {
		t.Fatalf("header or trailer: %q ... %q", b[:9], b[len(b)-8:])
	}
	i := bytes.LastIndex(b, []byte("startxref\n"))
	var xref int
	if _, err := fmt.Sscanf(string(b[i+len("startxref\n"):]), "%d", &xref); err != nil || !bytes.HasPrefix(b[xref:], []byte("xref\n")) {
		t.Fatalf("startxref %d: %v", xref, err)
	}
	lines := strings.Split(string(b[xref:]), "\n")
	var count int
	fmt.Sscanf(lines[1], "0 %d", &count)
	if want := 3 + 2*pages + 1; count != want {
		t.Fatalf("%d objects, want %d", count, want)
	}
	for n := 1; n < count; n++ {
		off, err := strconv.Atoi(strings.Fields(lines[2+n])[0])
		if err != nil || !bytes.HasPrefix(b[off:], []byte(fmt.Sprintf("%d 0 obj\n", n))) {
			t.Fatalf("object %d is not at offset %d", n, off)
		}
	}
}

func TestPDFIsWellFormedAndPaged(t *testing.T) {
	var d pdfDoc
	for i := 0; i < 130; i++ {
		d.add(fmt.Sprintf("line %d (with) \\ syntax and a rupee sign \u20b9", i))
	}
	b := d.bytes()
	perPage := (pageH - 2*margin) / lineH
	checkPDF(t, b, (130+perPage-1)/perPage)
	if !bytes.Contains(b, []byte(`(line 0 \(with\) \\ syntax and a rupee sign ?) '`)) {
		t.Fatal("text was not escaped")
	}
	if !bytes.Equal(b, (&pdfDoc{pages: d.pages}).bytes()) {
		t.Fatal("the same lines gave different bytes")
	}
	var empty pdfDoc
	checkPDF(t, empty.bytes(), 1)
}

func sampleInvoice() Invoice {
	at := time.Date(2026, 9, 10, 6, 30, 0, 0, time.UTC)
	return Invoice{UUID: "u", Kind: KindInvoice, Number: "ABC/2627/000001", FiscalYear: "2627", IssuedAt: at, SupplyAt: at,
		SellerName: "Shop A Jewellers", SellerGSTIN: "27ABCDE1234F1Z5", SellerStateCode: "27", SellerAddress: "1 Main Road, Pune",
		BuyerName: "Asha Rao", BuyerAddress: "5 Lake View", Metal: "gold", HSN: "7108", QuantityMg: 1_234, RatePaiseG: 8_345_000,
		GrossPaise: 103_000, DiscountPaise: 3_000, TotalPaise: 100_000, GSTBps: 300, Tax: SplitTax(100_000, 300)}
}

func TestRenderInvoice(t *testing.T) {
	in := sampleInvoice()
	b := RenderInvoice(in)
	checkPDF(t, b, 1)
	for _, want := range []string{"TAX INVOICE", "ABC/2627/000001", "27ABCDE1234F1Z5", "Asha Rao", "7108", "1.234", "1,030.00", "CGST @ 1.5%", "SGST @ 1.5%", "Discount"} {
		if !bytes.Contains(b, []byte(want)) {
			t.Errorf("the invoice does not show %q", want)
		}
	}
	if !bytes.Equal(b, RenderInvoice(in)) {
		t.Fatal("not deterministic")
	}
	cn := in
	cn.Kind, cn.Number, cn.OriginalNumber = KindCreditNote, "ABCC/2627/000001", "ABC/2627/000001"
	b = RenderInvoice(cn)
	if !bytes.Contains(b, []byte("CREDIT NOTE")) || !bytes.Contains(b, []byte("Against:")) {
		t.Fatal("the credit note does not name the invoice it cancels")
	}
}

func TestRenderStatement(t *testing.T) {
	at := time.Date(2026, 9, 10, 6, 30, 0, 0, time.UTC)
	st := Statement{UUID: "s", Month: "2026-09", WindowStart: time.Date(2026, 8, 31, 18, 30, 0, 0, time.UTC), WindowEnd: time.Date(2026, 9, 30, 18, 30, 0, 0, time.UTC),
		SellerName: "Shop A Jewellers", BuyerName: "Asha Rao", IssuedAt: at.AddDate(0, 1, 0),
		Gold:  MetalTotals{OpeningMg: 0, CreditMg: 1_000, DebitMg: -200, ClosingMg: 800},
		Lines: []StatementLine{{LineNo: 1, OccurredAt: at, Type: "buy_counter", Metal: "gold", QuantityMg: 1_000, AmountPaise: 100_000, BalanceMg: 1_000}}}
	for i := 0; i < 100; i++ {
		st.Lines = append(st.Lines, StatementLine{LineNo: i + 2, OccurredAt: at, Type: "withdrawal", Metal: "gold", QuantityMg: -2, BalanceMg: 998})
	}
	b := RenderStatement(st)
	checkPDF(t, b, 2) // 116 lines at 58 a page
	for _, want := range []string{"ACCOUNT STATEMENT 2026-09", "Asha Rao", "Shop A Jewellers", "buy counter", "0.800"} {
		if !bytes.Contains(b, []byte(want)) {
			t.Errorf("the statement does not show %q", want)
		}
	}
	empty := RenderStatement(Statement{Month: "2026-09", WindowStart: st.WindowStart, WindowEnd: st.WindowEnd})
	if !bytes.Contains(empty, []byte("No movements")) {
		t.Fatal("an empty month says nothing")
	}
}

func TestRenderInvoiceWithoutAMetalDoesNotPanic(t *testing.T) {
	in := sampleInvoice()
	in.Metal = ""
	b := RenderInvoice(in)
	checkPDF(t, b, 1)
	if metalTitle("") != "" || metalTitle("silver") != "Silver" {
		t.Fatal(metalTitle(""), metalTitle("silver"))
	}
}
