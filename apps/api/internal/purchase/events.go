package purchase

import "time"

// Events about an online purchase that the tenant's own systems can be told of (docs/webhooks.md). Each is saved in
// the transaction of the change it describes. Version 1 of their payloads is below: public ids, the metal, weights and
// amounts, and a UTC time. No contact detail, provider reference or reason text.
const (
	// EventCompleted: a captured payment was credited to the customer's wallet.
	EventCompleted = "purchase.completed"
	// EventRefunded: the gateway took the refund of a captured payment. A refund that the gateway later reports as
	// failed sends nothing; a new refund of the same payment sends this again.
	EventRefunded = "purchase.refunded"
)

// CompletedPayload is the payload of purchase.completed.
type CompletedPayload struct {
	TransactionUUID string    `json:"transaction_uuid"`
	PurchaseUUID    string    `json:"purchase_uuid"`
	CustomerUUID    string    `json:"customer_uuid"`
	Metal           string    `json:"metal"`
	QuantityMg      int64     `json:"quantity_mg"`
	AmountPaise     int64     `json:"amount_paise"`
	CompletedAt     time.Time `json:"completed_at"`
}

// RefundedPayload is the payload of purchase.refunded. It has no transaction and no quantity: the money of this
// payment never became metal.
type RefundedPayload struct {
	PurchaseUUID string    `json:"purchase_uuid"`
	PaymentUUID  string    `json:"payment_uuid"`
	CustomerUUID string    `json:"customer_uuid"`
	Metal        string    `json:"metal"`
	AmountPaise  int64     `json:"amount_paise"`
	RefundedAt   time.Time `json:"refunded_at"`
}
