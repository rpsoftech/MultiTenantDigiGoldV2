// Package notify is the small delivery interface for one time codes and receipts. Real providers (WhatsApp, SMS,
// email) come with the notifications work; until then the log sender and the recorder stand in.
package notify

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Purpose says what a one time code is for, so the message text can differ.
type Purpose string

const (
	PurposeLogin         Purpose = "login"
	PurposeCounterCredit Purpose = "counter_credit"
	PurposeWithdrawal    Purpose = "withdrawal"
)

// Receipt is the record of one completed money or metal movement. Money is paise and metal is milligrams.
// QuantityMg and ValuePaise are signed: negative is a debit from the customer's wallet.
type Receipt struct {
	Kind          string // "counter_credit" or "withdrawal"
	Reference     string // public uuid of the transaction
	IssuedAt      time.Time
	Metal         string
	QuantityMg    int64
	RatePaiseG    int64
	ValuePaise    int64
	DiscountPaise int64
	PaidPaise     int64 // what the customer paid, or was paid
	BalanceMg     int64 // wallet balance after the movement
	Note          string
}

// Sender delivers codes and receipts. Phone is the ten digit customer number.
type Sender interface {
	SendOTP(ctx context.Context, phone string, purpose Purpose, otp string) error
	SendReceipt(ctx context.Context, phone string, r Receipt) error
}

// LogSender writes to the log. For local work and staging only: it prints codes.
type LogSender struct{ Log *slog.Logger }

// SendOTP logs the code.
func (s LogSender) SendOTP(ctx context.Context, phone string, p Purpose, otp string) error {
	s.Log.InfoContext(ctx, "otp (log sender, not for production)", "phone", mask(phone), "purpose", string(p), "otp", otp)
	return nil
}

// SendReceipt logs the receipt reference.
func (s LogSender) SendReceipt(ctx context.Context, phone string, r Receipt) error {
	s.Log.InfoContext(ctx, "receipt (log sender)", "phone", mask(phone), "kind", r.Kind, "reference", r.Reference,
		"quantity_mg", r.QuantityMg, "value_paise", r.ValuePaise)
	return nil
}

func mask(p string) string {
	if len(p) < 4 {
		return "****"
	}
	return "******" + p[len(p)-4:]
}

// Sent is one delivered code.
type Sent struct {
	Phone   string
	Purpose Purpose
	OTP     string
}

// Recorder keeps everything it is asked to send. It is the mock for tests and can fail on demand.
type Recorder struct {
	mu       sync.Mutex
	Codes    []Sent
	Receipts []Receipt
	// FailOTP and FailReceipt make the next calls fail with the given error.
	FailOTP     error
	FailReceipt error
	// Flush, when set, runs before the recorded codes are read. Tests use it to let the event consumer deliver
	// what a request queued, so a read always sees every code that was asked for.
	Flush func()
}

func (r *Recorder) flush() {
	if r.Flush != nil {
		r.Flush()
	}
}

// SendOTP records the code.
func (r *Recorder) SendOTP(_ context.Context, phone string, p Purpose, otp string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.FailOTP != nil {
		return r.FailOTP
	}
	r.Codes = append(r.Codes, Sent{Phone: phone, Purpose: p, OTP: otp})
	return nil
}

// SendReceipt records the receipt.
func (r *Recorder) SendReceipt(_ context.Context, _ string, rc Receipt) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.FailReceipt != nil {
		return r.FailReceipt
	}
	r.Receipts = append(r.Receipts, rc)
	return nil
}

// LastCode returns the newest recorded code.
func (r *Recorder) LastCode() (Sent, bool) {
	r.flush()
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.Codes) == 0 {
		return Sent{}, false
	}
	return r.Codes[len(r.Codes)-1], true
}

// LastCodeFor returns the newest recorded code sent to the phone.
func (r *Recorder) LastCodeFor(phone string) (Sent, bool) {
	r.flush()
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := len(r.Codes) - 1; i >= 0; i-- {
		if r.Codes[i].Phone == phone {
			return r.Codes[i], true
		}
	}
	return Sent{}, false
}

// CodeCount is how many codes were recorded for the purpose.
func (r *Recorder) CodeCount(p Purpose) int {
	r.flush()
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, c := range r.Codes {
		if c.Purpose == p {
			n++
		}
	}
	return n
}

// ReceiptCount is how many receipts were recorded.
func (r *Recorder) ReceiptCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.Receipts)
}
