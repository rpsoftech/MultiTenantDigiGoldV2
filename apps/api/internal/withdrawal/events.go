package withdrawal

import "time"

// EventCompleted tells the tenant's own systems that metal left a wallet at the counter (docs/webhooks.md). It is
// saved in the transaction of the debit.
const EventCompleted = "withdrawal.completed"

// CompletedPayload is the payload of withdrawal.completed, version 1. A withdrawal is a weight: it carries no rate and
// no money value. No contact detail, code or note.
type CompletedPayload struct {
	TransactionUUID string    `json:"transaction_uuid"`
	WithdrawalUUID  string    `json:"withdrawal_uuid"`
	CustomerUUID    string    `json:"customer_uuid"`
	Metal           string    `json:"metal"`
	QuantityMg      int64     `json:"quantity_mg"`
	CompletedAt     time.Time `json:"completed_at"`
}
