package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
)

// Sales, SIP, withdrawal and KYC events. Their modules save them (docs/webhooks.md); this module only carries them to
// the tenant's endpoints.
const (
	EventPurchaseCompleted      = "purchase.completed"
	EventPurchaseRefunded       = "purchase.refunded"
	EventCounterCreditCompleted = "counter_credit.completed"
	EventSIPExecuted            = "sip.executed"
	EventSIPFailed              = "sip.failed"
	EventWithdrawalCompleted    = "withdrawal.completed"
	EventKYCVerified            = "kyc.verified"
)

// The structs below are what a tenant receives: public ids, the metal, weights in mg, amounts in paise and UTC times.
// Nothing about the customer's contact details or KYC documents. A withdrawal has no money value.
type purchaseCompletedData struct {
	TransactionUUID string    `json:"transaction_uuid"`
	PurchaseUUID    string    `json:"purchase_uuid"`
	CustomerUUID    string    `json:"customer_uuid"`
	Metal           string    `json:"metal"`
	QuantityMg      int64     `json:"quantity_mg"`
	AmountPaise     int64     `json:"amount_paise"`
	CompletedAt     time.Time `json:"completed_at"`
}

type purchaseRefundedData struct {
	PurchaseUUID string    `json:"purchase_uuid"`
	PaymentUUID  string    `json:"payment_uuid"`
	CustomerUUID string    `json:"customer_uuid"`
	Metal        string    `json:"metal"`
	AmountPaise  int64     `json:"amount_paise"`
	RefundedAt   time.Time `json:"refunded_at"`
}

type counterCreditCompletedData struct {
	TransactionUUID string    `json:"transaction_uuid"`
	CreditUUID      string    `json:"credit_uuid"`
	CustomerUUID    string    `json:"customer_uuid"`
	Metal           string    `json:"metal"`
	QuantityMg      int64     `json:"quantity_mg"`
	AmountPaise     int64     `json:"amount_paise"`
	CompletedAt     time.Time `json:"completed_at"`
}

type sipExecutedData struct {
	TransactionUUID string    `json:"transaction_uuid"`
	SIPUUID         string    `json:"sip_uuid"`
	CustomerUUID    string    `json:"customer_uuid"`
	Metal           string    `json:"metal"`
	QuantityMg      int64     `json:"quantity_mg"`
	AmountPaise     int64     `json:"amount_paise"`
	ExecutedAt      time.Time `json:"executed_at"`
}

type sipFailedData struct {
	SIPUUID      string    `json:"sip_uuid"`
	CustomerUUID string    `json:"customer_uuid"`
	Metal        string    `json:"metal"`
	AmountPaise  int64     `json:"amount_paise"`
	Outcome      string    `json:"outcome"`
	ScheduledFor time.Time `json:"scheduled_for"`
	FailedAt     time.Time `json:"failed_at"`
}

type withdrawalCompletedData struct {
	TransactionUUID string    `json:"transaction_uuid"`
	WithdrawalUUID  string    `json:"withdrawal_uuid"`
	CustomerUUID    string    `json:"customer_uuid"`
	Metal           string    `json:"metal"`
	QuantityMg      int64     `json:"quantity_mg"`
	CompletedAt     time.Time `json:"completed_at"`
}

type kycVerifiedData struct {
	CustomerUUID string    `json:"customer_uuid"`
	Tier         string    `json:"tier"`
	VerifiedAt   time.Time `json:"verified_at"`
}

// contract reads a payload into the fields of its contract and writes them again, so a field added to the event later
// does not leave the platform by accident. customer_uuid is in every one of them.
type contract func(json.RawMessage) ([]byte, error)

func only[T any](raw json.RawMessage) ([]byte, error) {
	var id struct {
		CustomerUUID string `json:"customer_uuid"`
	}
	var p T
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	if err := json.Unmarshal(raw, &id); err != nil || id.CustomerUUID == "" {
		return nil, errors.New("no customer")
	}
	return json.Marshal(p)
}

var businessContracts = map[string]contract{
	EventPurchaseCompleted:      only[purchaseCompletedData],
	EventPurchaseRefunded:       only[purchaseRefundedData],
	EventCounterCreditCompleted: only[counterCreditCompletedData],
	EventSIPExecuted:            only[sipExecutedData],
	EventSIPFailed:              only[sipFailedData],
	EventWithdrawalCompleted:    only[withdrawalCompletedData],
	EventKYCVerified:            only[kycVerifiedData],
}

// fanOutBusiness turns one of these events into a delivery for every endpoint of the same tenant that takes the type.
func (s *Service) fanOutBusiness(eventType string, read contract) func(context.Context, events.Event) error {
	return func(ctx context.Context, ev events.Event) error {
		data, err := read(ev.Payload)
		if err != nil {
			return events.Permanent(fmt.Errorf("webhooks: %s payload is not readable", eventType))
		}
		return s.queue(ctx, ev, eventType, data)
	}
}
