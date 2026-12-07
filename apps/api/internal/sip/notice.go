package sip

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// Kinds of notice a customer gets about a SIP.
const (
	KindReminder  = "reminder"
	KindSuccess   = "success"
	KindFailure   = "failure"
	KindCancelled = "cancelled"
)

// Notice is what a customer is told. Money is paise, metal is milligrams. It carries no secrets.
type Notice struct {
	Kind            string
	SIPUUID         string
	RunUUID         string // empty for KindCancelled
	Metal           string
	AmountPaise     int64
	ScheduledFor    time.Time
	QuantityMg      int64 // KindSuccess
	RatePaiseG      int64 // KindSuccess
	TransactionUUID string
	FailureReason   string // KindFailure: a short code
	FailureCount    int    // failed debits in a row, KindFailure and KindCancelled
	CancelReason    string // KindCancelled: "failed_debits" or "customer"
}

// Notifier delivers notices. The notification work (WhatsApp, SMS, email) implements it; until then LogNotifier
// stands in. Phone is the ten digit customer number.
type Notifier interface {
	Notify(ctx context.Context, phone string, n Notice) error
}

// LogNotifier writes the notice to the log with the phone masked.
type LogNotifier struct{ Log *slog.Logger }

// Notify implements Notifier.
func (l LogNotifier) Notify(ctx context.Context, phone string, n Notice) error {
	l.Log.InfoContext(ctx, "sip notice (log notifier)", "kind", n.Kind, "sip", n.SIPUUID, "run", n.RunUUID,
		"phone", maskPhone(phone), "amount_paise", n.AmountPaise)
	return nil
}

func maskPhone(p string) string {
	if len(p) < 4 {
		return "****"
	}
	return "******" + p[len(p)-4:]
}

// Recorder keeps every notice. It is the notifier for tests and can fail on demand.
type Recorder struct {
	mu      sync.Mutex
	Fail    error
	notices []Notice
	phones  []string
}

// Notify implements Notifier.
func (r *Recorder) Notify(_ context.Context, phone string, n Notice) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Fail != nil {
		return r.Fail
	}
	r.notices = append(r.notices, n)
	r.phones = append(r.phones, phone)
	return nil
}

// Notices returns what was recorded, oldest first.
func (r *Recorder) Notices() []Notice {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Notice(nil), r.notices...)
}

// Phones returns the phone of each recorded notice, in the same order.
func (r *Recorder) Phones() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.phones...)
}

// Count returns how many notices of the kind were recorded.
func (r *Recorder) Count(kind string) int {
	r.mu.Lock()
	defer r.mu.Unlock()
	n := 0
	for _, x := range r.notices {
		if x.Kind == kind {
			n++
		}
	}
	return n
}
