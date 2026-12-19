package ledger_test

import (
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
)

// onlineBuy is a credit paid through a payment gateway by a customer on the web or in the app.
func onlineBuy(customer int64, key string, mg int64) ledger.Posting {
	p := credit(customer, key, mg)
	p.Type, p.PaymentMode = ledger.TypeBuyOnline, "online"
	return p
}
