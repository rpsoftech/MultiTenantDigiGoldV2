package sip

import "strings"

// What the customer reads for the reason of a failed debit. The stored value is a short machine code (a provider
// code or one of this package's own); the wording here is fixed, so no provider text reaches a customer.
func failureText(code string) string {
	switch code {
	case ReasonFulfilmentFailed:
		return "we could not complete the purchase and your money was returned"
	case reasonPricing:
		return "the amount is not allowed for this purchase"
	case "insufficient_funds":
		return "there was not enough balance in your account"
	}
	return "the payment was declined (" + strings.ReplaceAll(code, "_", " ") + ")"
}

// What the customer reads for the reason of a cancelled SIP.
func cancelText(reason string) string {
	switch reason {
	case CancelFailedDebits:
		return "three debits in a row failed"
	case CancelByCustomer:
		return "you cancelled it"
	}
	return "it was stopped"
}
