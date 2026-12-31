// Package invoice issues GST invoices, credit notes and monthly statements from ledger records.
//
// Rules it keeps:
//   - A document is derived from a completed sale or from the ledger and is immutable once issued. A correction is a
//     credit note (for a reversed sale) or a later statement, never an edit.
//   - The numbers of a series (invoices, credit notes) have no gaps inside a tenant and a financial year.
//   - Issuing is idempotent: asking again for the same sale or the same month returns the document issued first.
//   - The server works out the tax. Money is integer paise and metal is integer milligrams.
//   - A document holds the buyer's name and address only; it never holds PAN, Aadhaar or any other KYC number.
package invoice

import (
	"fmt"
	"time"
)

// IST is India time. Financial years, statement months and dates shown to people follow it.
var IST = time.FixedZone("IST", 5*3600+1800)

// Document kinds.
const (
	KindInvoice    = "invoice"
	KindCreditNote = "credit_note"
)

// Tax is the split of a GST inclusive amount.
type Tax struct {
	TaxablePaise int64
	CGSTPaise    int64
	SGSTPaise    int64
	IGSTPaise    int64
}

// SplitTax splits total (GST included) at bps (300 = 3%) into the taxable value and the tax. The taxable value is
// rounded half up and the tax is what remains, so the parts always add up to the total. The sale is treated as
// supplied inside the seller's state: the tax is shared between CGST and SGST and an odd paise goes to SGST.
func SplitTax(total, bps int64) Tax {
	if total <= 0 || bps <= 0 {
		return Tax{TaxablePaise: max(total, 0)}
	}
	den := 10_000 + bps
	taxable := (total*10_000 + den/2) / den
	tax := total - taxable
	cgst := tax / 2
	return Tax{TaxablePaise: taxable, CGSTPaise: cgst, SGSTPaise: tax - cgst}
}

// FiscalYear returns the Indian financial year (1 April to 31 March) of t as four digits: 2627 for April 2026 to
// March 2027.
func FiscalYear(t time.Time) string {
	t = t.In(IST)
	y := t.Year()
	if t.Month() < time.April {
		y--
	}
	return fmt.Sprintf("%02d%02d", y%100, (y+1)%100)
}

// FiscalYearLabel writes a stored financial year for people: 2627 becomes 2026-27.
func FiscalYearLabel(fy string) string {
	if len(fy) != 4 {
		return fy
	}
	return "20" + fy[:2] + "-" + fy[2:]
}

// Number builds a document number: prefix/year/serial, for example ABC/2627/000012. A credit note adds C to the
// prefix (ABCC/2627/000003). It never passes 16 characters, the longest number GST allows.
func Number(kind, prefix, fy string, seq int) string {
	if kind == KindCreditNote {
		prefix += "C"
	}
	return fmt.Sprintf("%s/%s/%06d", prefix, fy, seq)
}

// HSN is the customs heading printed on the invoice: 7108 for gold, 7106 for silver.
func HSN(metal string) string {
	if metal == "silver" {
		return "7106"
	}
	return "7108"
}

// Month is a statement month in India time.
type Month struct{ Year, Month int }

// ParseMonth reads YYYY-MM.
func ParseMonth(s string) (Month, error) {
	t, err := time.Parse("2006-01", s)
	if err != nil {
		return Month{}, fmt.Errorf("month must be YYYY-MM")
	}
	return Month{t.Year(), int(t.Month())}, nil
}

// Start is the first instant of the month in India time.
func (m Month) Start() time.Time { return time.Date(m.Year, time.Month(m.Month), 1, 0, 0, 0, 0, IST) }

// End is the first instant after the month.
func (m Month) End() time.Time { return m.Start().AddDate(0, 1, 0) }

// String is YYYY-MM.
func (m Month) String() string { return fmt.Sprintf("%04d-%02d", m.Year, m.Month) }
