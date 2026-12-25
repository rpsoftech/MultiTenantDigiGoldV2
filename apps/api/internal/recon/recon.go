// Package recon compares, once a day per tenant, the payment gateway against our purchase rows and our ledger, and
// stores a versioned, append-only report of what does not match (issue #21). It also compares the dynamic price sales
// with the vendor orders (issue #148). It only reads the money tables: a
// finding never changes the ledger. A correction is a separate, reviewed action. See docs/reconciliation.md.
package recon

import (
	"context"
	"errors"
	"time"
)

// IST is India Standard Time. India has no daylight saving, so a fixed offset is exact and needs no time zone data.
var IST = time.FixedZone("Asia/Kolkata", 5*3600+1800)

// Finding types. They match the check constraint on recon_findings.
const (
	// MissingCredit: the gateway captured the money and we recorded the payment, but no ledger credit exists (or the
	// payment is recorded as failed). The customer paid and got no metal.
	MissingCredit = "missing_credit"
	// CreditWithoutCapture: a ledger credit or a credited payment row exists, but the gateway shows no captured payment.
	// Metal was given for money that is not there.
	CreditWithoutCapture = "credit_without_captured_payment"
	// AmountMismatch: the gateway's captured amount differs from the amount on our payment row or ledger credit.
	AmountMismatch = "amount_mismatch"
	// MetalMismatch: the metal credited differs from the metal the purchase locked.
	MetalMismatch = "metal_mismatch"
	// DuplicateCredit: one gateway payment, or one purchase, was credited more than once.
	DuplicateCredit = "duplicate_credit"
	// RefundedButCredited: the gateway gave the money back but the metal stays credited.
	RefundedButCredited = "refunded_but_credited"
	// CapturedUnrecorded: the gateway captured a payment we have no record of at all.
	CapturedUnrecorded = "captured_unrecorded"
	// VendorOrderMissing: metal was sold at a dynamic price and no vendor order was queued for it.
	VendorOrderMissing = "vendor_order_missing"
	// VendorOrderFailed: the vendor refused the order. It is not sent again until staff set it back.
	VendorOrderFailed = "vendor_order_failed"
	// VendorOrderPending: the order was still not bought when the day was reconciled. The shop carries the rate risk.
	VendorOrderPending = "vendor_order_pending"
	// VendorOrderMismatch: the order's metal or quantity is not the sale's, or no dynamic price sale is behind it.
	VendorOrderMismatch = "vendor_order_mismatch"
	// VendorOrderReversedSale: the sale was reversed in the ledger, yet its order was bought or is still to be bought.
	// The shop holds metal no customer has.
	VendorOrderReversedSale = "vendor_order_reversed_sale"
)

// Severity of a finding.
const (
	// SevCritical: metal exists with no money behind it. The shop is at a loss.
	SevCritical = "critical"
	// SevHigh: money and metal disagree and a customer or the shop is out of pocket.
	SevHigh = "high"
	// SevMedium: a record disagrees with another but no money is missing.
	SevMedium = "medium"
)

// Report and check states. They match the check constraints on recon_reports.
const (
	StatusCompleted = "completed"
	StatusSkipped   = "skipped"
	StatusFailed    = "failed"

	GatewayChecked     = "checked"
	GatewayNone        = "no_gateway"
	GatewayFailed      = "failed"
	VendorChecked      = "checked"
	VendorNotAvailable = "not_available"
)

// Failure codes of a failed run. Short machine codes: never gateway text, never a payload.
const (
	FailGatewayUnavailable = "gateway_unavailable"
	FailGatewayRejected    = "gateway_rejected"
	FailProviderUnknown    = "provider_not_registered"
	FailCredentials        = "credentials_unreadable"
	FailTooManyUnlisted    = "too_many_unlisted_payments"
)

// ErrNotAvailable is what a source returns when there is nothing real to compare against yet.
var ErrNotAvailable = errors.New("recon: not available")

// Day is a business day in IST.
type Day struct{ Year, Month, Day int }

// DayOf returns the IST business day that contains t.
func DayOf(t time.Time) Day {
	y, m, d := t.In(IST).Date()
	return Day{y, int(m), d}
}

// ParseDay reads YYYY-MM-DD.
func ParseDay(s string) (Day, error) {
	t, err := time.ParseInLocation("2006-01-02", s, IST)
	if err != nil {
		return Day{}, err
	}
	return DayOf(t), nil
}

// String is YYYY-MM-DD.
func (d Day) String() string { return d.Time().Format("2006-01-02") }

// Time is midnight IST at the start of the day.
func (d Day) Time() time.Time { return time.Date(d.Year, time.Month(d.Month), d.Day, 0, 0, 0, 0, IST) }

// Bounds are the start (inclusive) and end (exclusive) of the day in UTC.
func (d Day) Bounds() (from, to time.Time) {
	s := d.Time()
	return s.UTC(), s.AddDate(0, 0, 1).UTC()
}

// AddDays moves by n days.
func (d Day) AddDays(n int) Day { return DayOf(d.Time().AddDate(0, 0, n)) }

// Payment is one payment as we hold it (the purchase module's payment row).
type Payment struct {
	UUID, PurchaseUUID, Provider, ProviderPaymentID string
	Status                                          string // failed, credited, refund_due, refunded, refund_failed
	AmountPaise                                     int64
	Metal                                           string
	QuantityMg                                      int64
	CreditedInPurchase                              int
	PaidAt                                          time.Time
}

// Credit is one online purchase credit in the ledger.
type Credit struct {
	Key, ProviderPaymentID, TransactionUUID, Metal string
	AmountPaise, QuantityMg                        int64
	EntryCount                                     int
	// Reversed is true when the whole credit was reversed.
	Reversed bool
}

// Payments is the purchase module as the job sees it. The tenant is in ctx.
type Payments interface {
	// On lists payments whose gateway time (our own when there is none) is in [from, to).
	On(ctx context.Context, from, to time.Time) ([]Payment, error)
	// ByIDs lists payments of one provider under the given gateway payment ids.
	ByIDs(ctx context.Context, provider string, ids []string) ([]Payment, error)
}

// Ledger is the ledger as the job sees it. The tenant is in ctx. It never writes.
type Ledger interface {
	// OnlineCreditsOn lists online purchase credits created in [from, to).
	OnlineCreditsOn(ctx context.Context, from, to time.Time) ([]Credit, error)
	// OnlineCreditsByKeys lists online purchase credits under the given ledger idempotency keys.
	OnlineCreditsByKeys(ctx context.Context, keys []string) ([]Credit, error)
	// OnlineCreditsReversedIn lists online purchase credits, of any day, that were reversed in [from, to).
	OnlineCreditsReversedIn(ctx context.Context, from, to time.Time) ([]Credit, error)
}

// Vendor compares the ledger with the vendor's orders for a day. OrderCheck is the real one. A source that cannot look
// says ErrNotAvailable and the report records vendor_check = not_available. It never answers "all clear" for data it
// did not look at.
type Vendor interface {
	Check(ctx context.Context, day Day, from, to time.Time) ([]Finding, error)
}

// NoVendor is a Vendor that compares nothing and says so.
type NoVendor struct{}

// Check implements Vendor.
func (NoVendor) Check(context.Context, Day, time.Time, time.Time) ([]Finding, error) {
	return nil, ErrNotAvailable
}

// Finding is one mismatch. It carries our public ids, the gateway's payment id, paise and milligrams, and nothing else.
type Finding struct {
	Type, Severity                             string
	Provider, ProviderPaymentID                string
	PurchaseUUID, PaymentUUID, TransactionUUID string
	Metal                                      string
	ExpectedPaise, ActualPaise                 *int64
	ExpectedMg, ActualMg                       *int64
}

// Summary counts what a run looked at.
type Summary struct {
	GatewayPayments      int   `json:"gateway_payments"`
	RecordedPayments     int   `json:"recorded_payments"`
	LedgerCredits        int   `json:"ledger_credits"`
	GatewayCapturedPaise int64 `json:"gateway_captured_paise"`
	LedgerCreditedPaise  int64 `json:"ledger_credited_paise"`
	GoldMg               int64 `json:"ledger_credited_gold_mg"`
	SilverMg             int64 `json:"ledger_credited_silver_mg"`
	Findings             int   `json:"finding_count"`
	Critical             int   `json:"critical_count"`
}
