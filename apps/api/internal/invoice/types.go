package invoice

import (
	"errors"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/invoice/invoicedb"
)

// Errors a caller maps to client answers.
var (
	ErrNotFound          = errors.New("invoice: not found")
	ErrBadRequest        = errors.New("invoice: bad request")
	ErrNotConfigured     = errors.New("invoice: the shop has not set its invoice details")
	ErrProfileIncomplete = errors.New("invoice: the customer has not given a name")
	// ErrNotInvoiceable is a sale that has no invoice: not a completed purchase, or one the ledger has reversed.
	ErrNotInvoiceable = errors.New("invoice: this transaction cannot be invoiced")
	// ErrNotReversed is a credit note asked for a sale the ledger has not reversed.
	ErrNotReversed = errors.New("invoice: the sale was not reversed")
	// ErrMonthOpen is a statement asked for a month that has not ended.
	ErrMonthOpen = errors.New("invoice: the month has not ended")
	ErrLinks     = errors.New("invoice: download links are not set up")
)

// Profile is the seller's tax details.
type Profile struct {
	LegalName     string
	GSTIN         string
	StateCode     string
	Address       string
	InvoicePrefix string
	UpdatedAt     time.Time
}

// Invoice is an issued tax invoice or credit note.
type Invoice struct {
	UUID            string
	Kind            string
	Number          string
	FiscalYear      string
	CustomerID      int64
	TransactionUUID string
	OriginalNumber  string
	IssuedAt        time.Time
	SupplyAt        time.Time
	SellerName      string
	SellerGSTIN     string
	SellerStateCode string
	SellerAddress   string
	BuyerName       string
	BuyerAddress    string
	Metal           string
	HSN             string
	QuantityMg      int64
	RatePaiseG      int64
	GrossPaise      int64
	DiscountPaise   int64
	TotalPaise      int64
	GSTBps          int32
	Tax             Tax
	// Replayed is true when the document already existed and was returned as it was.
	Replayed bool
	id       int64
}

func fromRow(r invoicedb.Invoice) Invoice {
	return Invoice{UUID: r.Uuid, Kind: r.Kind, Number: r.Number, FiscalYear: r.FiscalYear, CustomerID: r.CustomerID,
		TransactionUUID: r.TransactionUuid, IssuedAt: r.IssuedAt, SupplyAt: r.SupplyAt, SellerName: r.SellerLegalName, SellerGSTIN: r.SellerGstin,
		SellerStateCode: r.SellerStateCode, SellerAddress: r.SellerAddress, BuyerName: r.BuyerName, BuyerAddress: r.BuyerAddress,
		Metal: string(r.Metal), HSN: r.HsnCode, QuantityMg: r.QuantityMg, RatePaiseG: r.RatePaiseG, GrossPaise: r.GrossPaise,
		DiscountPaise: r.DiscountPaise, TotalPaise: r.TotalPaise, GSTBps: r.GstBps,
		Tax: Tax{TaxablePaise: r.TaxablePaise, CGSTPaise: r.CgstPaise, SGSTPaise: r.SgstPaise, IGSTPaise: r.IgstPaise}, id: r.ID}
}

// StatementLine is one ledger movement on a statement.
type StatementLine struct {
	LineNo          int
	OccurredAt      time.Time
	TransactionUUID string
	EntryUUID       string
	Type            string
	Metal           string
	QuantityMg      int64
	AmountPaise     int64
	RatePaiseG      int64
	BalanceMg       int64
}

// MetalTotals are one metal's opening balance, movements and closing balance in milligrams.
type MetalTotals struct {
	OpeningMg, CreditMg, DebitMg, ClosingMg int64
}

// Statement is one closed month of one customer.
type Statement struct {
	UUID        string
	Month       string // YYYY-MM
	WindowStart time.Time
	WindowEnd   time.Time
	SellerName  string
	BuyerName   string
	Gold        MetalTotals
	Silver      MetalTotals
	IssuedAt    time.Time
	Lines       []StatementLine
	Replayed    bool
}
