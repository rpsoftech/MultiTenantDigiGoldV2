package counter

import "time"

// EventCompleted tells the tenant's own systems that a counter credit was confirmed and credited (docs/webhooks.md).
// It is saved in the transaction of the ledger entry.
const EventCompleted = "counter_credit.completed"

// CompletedPayload is the payload of counter_credit.completed, version 1. AmountPaise is the value of the metal at the
// shop price, before any counter discount, as in the API. No contact detail or code.
type CompletedPayload struct {
	TransactionUUID string    `json:"transaction_uuid"`
	CreditUUID      string    `json:"credit_uuid"`
	CustomerUUID    string    `json:"customer_uuid"`
	Metal           string    `json:"metal"`
	QuantityMg      int64     `json:"quantity_mg"`
	AmountPaise     int64     `json:"amount_paise"`
	CompletedAt     time.Time `json:"completed_at"`
}
