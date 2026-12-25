package notify

import (
	"fmt"
	"strings"
)

// Message kinds. Each has one template. WhatsApp sends a pre-approved template by Name with the parameters in the
// order of Params; email and any provider without templates send Subject and Text.
const (
	KindOTPLogin         = "otp.login"
	KindOTPCounterCredit = "otp.counter_credit"
	KindOTPWithdrawal    = "otp.withdrawal"

	KindOTPCounterCustomer = "otp.counter_customer"

	KindReceiptCounterCredit = "receipt.counter_credit"
	KindReceiptWithdrawal    = "receipt.withdrawal"
	KindPurchaseCompleted    = "purchase.completed"
	KindPurchaseRefunded     = "purchase.refunded"
	KindSIPExecuted          = "sip.executed"
	KindSIPFailed            = "sip.failed"
	KindSIPReminder          = "sip.reminder"
	KindSIPCancelled         = "sip.cancelled"
	KindKYCVerified          = "kyc.verified"
	KindKYCRejected          = "kyc.rejected"
	KindSupportReply         = "support.reply"
	KindSupportStatus        = "support.status"

	// A redemption request the fraud check held: lifted, or closed because nobody decided in time.
	KindWithdrawalReleased     = "withdrawal.released"
	KindWithdrawalReviewClosed = "withdrawal.review_closed"
)

// Template is the fixed wording of one kind. Text holds {name} placeholders filled from the parameters.
type Template struct {
	// Name is the template name registered with the WhatsApp provider.
	Name string
	// Params are the placeholder names in the order WhatsApp expects them.
	Params  []string
	Subject string
	Text    string
}

// Content is a rendered template.
type Content struct {
	Template string   // provider template name
	Params   []string // values in the order of the template's parameters
	Subject  string
	Text     string
}

var templates = map[string]Template{
	KindOTPLogin: {Name: "otp_login", Params: []string{"otp"}, Subject: "Your login code",
		Text: "{otp} is your login code. Do not share it with anyone. It expires soon."},
	KindOTPCounterCredit: {Name: "otp_counter_credit", Params: []string{"otp"}, Subject: "Your counter confirmation code",
		Text: "{otp} is your code to confirm a purchase at the counter. Share it only with the shop staff in front of you. It expires soon."},
	KindOTPWithdrawal: {Name: "otp_withdrawal", Params: []string{"otp"}, Subject: "Your withdrawal code",
		Text: "{otp} is your code to withdraw from your wallet. Share it only with the shop staff in front of you. It expires soon."},

	KindOTPCounterCustomer: {Name: "otp_counter_customer", Params: []string{"otp"}, Subject: "Your code to open an account",
		Text: "{otp} is your code to open an account at the counter. Share it only with the shop staff in front of you. It expires soon."},

	KindReceiptCounterCredit: {Name: "receipt_counter_credit",
		Params:  []string{"shop", "metal", "quantity", "paid", "date", "reference", "balance"},
		Subject: "Receipt for your {metal} purchase",
		Text: "{shop}: your {metal} purchase of {quantity} for {paid} is confirmed on {date}. " +
			"Reference {reference}. Wallet balance {balance}."},
	KindReceiptWithdrawal: {Name: "receipt_withdrawal",
		Params:  []string{"shop", "metal", "quantity", "date", "reference", "balance"},
		Subject: "Receipt for your {metal} withdrawal",
		Text: "{shop}: you withdrew {quantity} of {metal} on {date}. " +
			"Reference {reference}. Wallet balance {balance}."},
	KindPurchaseCompleted: {Name: "purchase_completed",
		Params:  []string{"shop", "metal", "quantity", "paid", "date", "reference"},
		Subject: "Your {metal} purchase",
		Text:    "{shop}: you bought {quantity} of {metal} for {paid} on {date}. Reference {reference}."},
	KindPurchaseRefunded: {Name: "purchase_refunded",
		Params:  []string{"shop", "paid", "date", "reason"},
		Subject: "Your payment was refunded",
		Text: "{shop}: your payment of {paid} on {date} could not be used for a purchase ({reason}) and has been refunded " +
			"in full. It reaches your account in a few days."},
	KindSIPExecuted: {Name: "sip_executed",
		Params:  []string{"shop", "metal", "quantity", "paid", "date", "reference"},
		Subject: "Your {metal} SIP instalment",
		Text:    "{shop}: your SIP bought {quantity} of {metal} for {paid} on {date}. Reference {reference}."},
	KindSIPFailed: {Name: "sip_failed",
		Params:  []string{"shop", "metal", "paid", "date", "reason"},
		Subject: "Your {metal} SIP instalment did not go through",
		Text:    "{shop}: your SIP instalment of {paid} for {metal} on {date} did not go through: {reason}."},
	KindSIPReminder: {Name: "sip_reminder",
		Params:  []string{"shop", "metal", "paid", "date"},
		Subject: "Your {metal} SIP instalment is coming up",
		Text:    "{shop}: your SIP instalment of {paid} for {metal} will be debited on {date}. Keep the amount ready in your account."},
	KindSIPCancelled: {Name: "sip_cancelled",
		Params:  []string{"shop", "metal", "paid", "reason"},
		Subject: "Your {metal} SIP is cancelled",
		Text:    "{shop}: your SIP of {paid} for {metal} is cancelled: {reason}."},
	KindKYCVerified: {Name: "kyc_verified",
		Params:  []string{"shop"},
		Subject: "Your KYC is complete",
		Text:    "{shop}: your KYC is verified. You can now buy up to the higher limit."},
	KindKYCRejected: {Name: "kyc_rejected",
		Params:  []string{"shop", "reason"},
		Subject: "Your KYC could not be verified",
		Text:    "{shop}: we could not verify your KYC: {reason}. You can try again with the right details."},
	KindSupportReply: {Name: "support_reply",
		Params:  []string{"shop", "subject"},
		Subject: "New reply to your support request",
		Text:    "{shop}: there is a new reply to your support request \"{subject}\". Open the app to read it."},
	KindSupportStatus: {Name: "support_status",
		Params:  []string{"shop", "subject", "status"},
		Subject: "Your support request is {status}",
		Text:    "{shop}: your support request \"{subject}\" is now {status}."},
	KindWithdrawalReleased: {Name: "withdrawal_released",
		Params:  []string{"shop", "metal", "quantity"},
		Subject: "Your {metal} withdrawal is ready",
		Text: "{shop}: the review of your request to withdraw {quantity} of {metal} is over. Use the new code we sent you " +
			"at the counter before it expires."},
	KindWithdrawalReviewClosed: {Name: "withdrawal_review_closed",
		Params:  []string{"shop", "metal", "quantity"},
		Subject: "Your {metal} withdrawal request is closed",
		Text: "{shop}: your request to withdraw {quantity} of {metal} was closed because its review was not finished in time. " +
			"The {metal} is back in your balance. You can ask again."},
}

// Kinds lists every kind that has a template.
func Kinds() []string {
	out := make([]string, 0, len(templates))
	for k := range templates {
		out = append(out, k)
	}
	return out
}

// TransactionBacked reports whether the message of the kind is about one transaction. Its event carries only the
// transaction uuid and the consumer reads the amounts and the customer from the ledger. Other kinds carry the
// customer uuid and display parameters.
func TransactionBacked(kind string) bool {
	switch kind {
	case KindReceiptCounterCredit, KindReceiptWithdrawal, KindPurchaseCompleted, KindSIPExecuted:
		return true
	}
	return false
}

// KnownKind reports whether the kind has a template.
func KnownKind(kind string) bool { _, ok := templates[kind]; return ok }

// TemplateOf returns the template of a kind.
func TemplateOf(kind string) (Template, bool) { t, ok := templates[kind]; return t, ok }

// Render fills the template of kind. A missing parameter is an error, so a message never goes out with a hole in it.
// Values are flattened to one line, because WhatsApp refuses newlines and tabs inside a parameter.
func Render(kind string, params map[string]string) (Content, error) {
	t, ok := templates[kind]
	if !ok {
		return Content{}, fmt.Errorf("notify: no template for kind %q", kind)
	}
	values := make([]string, len(t.Params))
	pairs := make([]string, 0, len(t.Params)*2)
	for i, name := range t.Params {
		v, ok := params[name]
		if !ok {
			return Content{}, fmt.Errorf("notify: kind %q needs parameter %q", kind, name)
		}
		v = oneLine(v)
		values[i] = v
		pairs = append(pairs, "{"+name+"}", v)
	}
	r := strings.NewReplacer(pairs...)
	return Content{Template: t.Name, Params: values, Subject: r.Replace(t.Subject), Text: r.Replace(t.Text)}, nil
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
