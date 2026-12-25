package sip

import "time"

// Events about SIP debits that the tenant's own systems can be told of (docs/webhooks.md). Each is saved in the
// transaction that closes the run, so a run makes one event at most.
const (
	// EventExecuted: a debit was collected and credited.
	EventExecuted = "sip.executed"
	// EventFailed: a due run ended without a debit and will not be tried again. The outcome says why: failed (refused,
	// or collected and given back), skipped_market (no usable rate or market closed for too long) or skipped_late
	// (found too long after its time). A holiday or a paused or cancelled SIP is not a failed run.
	EventFailed = "sip.failed"
)

// ExecutedPayload is the payload of sip.executed, version 1. AmountPaise is what was debited.
type ExecutedPayload struct {
	TransactionUUID string    `json:"transaction_uuid"`
	SIPUUID         string    `json:"sip_uuid"`
	CustomerUUID    string    `json:"customer_uuid"`
	Metal           string    `json:"metal"`
	QuantityMg      int64     `json:"quantity_mg"`
	AmountPaise     int64     `json:"amount_paise"`
	ExecutedAt      time.Time `json:"executed_at"`
}

// FailedPayload is the payload of sip.failed, version 1. AmountPaise is what was not debited. No reason text or
// provider code.
type FailedPayload struct {
	SIPUUID      string    `json:"sip_uuid"`
	CustomerUUID string    `json:"customer_uuid"`
	Metal        string    `json:"metal"`
	AmountPaise  int64     `json:"amount_paise"`
	Outcome      string    `json:"outcome"`
	ScheduledFor time.Time `json:"scheduled_for"`
	FailedAt     time.Time `json:"failed_at"`
}
