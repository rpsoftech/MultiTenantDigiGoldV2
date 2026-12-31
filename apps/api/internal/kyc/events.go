package kyc

import "time"

// EventVerified tells the tenant's own systems that a customer passed KYC (docs/webhooks.md). It is saved in the
// transaction that raises the customer's tier.
const EventVerified = "kyc.verified"

// VerifiedPayload is the payload of kyc.verified, version 1: who, the tier and when. No PAN (not even masked), name or
// provider reference.
type VerifiedPayload struct {
	CustomerUUID string    `json:"customer_uuid"`
	Tier         string    `json:"tier"`
	VerifiedAt   time.Time `json:"verified_at"`
}
