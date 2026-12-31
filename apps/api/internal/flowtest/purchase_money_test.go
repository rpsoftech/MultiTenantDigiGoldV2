package flowtest

import (
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
)

// The online purchase routes in moneyRoutes. TestMoneyWritesAreIdempotent replays each with the same input one
// after another and all at once, and sends it as the other tenant. The webhook is replayed signed with the same
// secret, so its answer and the one ledger entry must not change.

func purchaseSetup(t *testing.T, e *Env, phone string) *purchaseWorld {
	t.Helper()
	return &purchaseWorld{e: e, cust: e.Customer(t, e.A, phone), creds: e.ConfigurePayments(t, e.A)}
}

var purchaseCreateRoute = moneyRoute{
	route: "POST /v1/purchases", replayStatuses: []int{200},
	setup: func(t *testing.T, e *Env) scenario {
		w := purchaseSetup(t, e, "9876550001")
		custB := e.Customer(t, e.B, "9876550001")
		key := Key("pcreate")
		body := w.body(t)
		return scenario{
			call: func(other bool) (Resp, error) {
				if other { // tenant B has no payment configuration, so the same request cannot buy there
					return e.TryCall(custB, "POST", "/v1/purchases", key, body)
				}
				return e.TryCall(w.cust, "POST", "/v1/purchases", key, body)
			},
			ids: []string{"uuid", "order_id"}, rows: `SELECT count(*) FROM purchases`, wantRows: 1,
		}
	},
}

var purchaseConfirmRoute = moneyRoute{
	route: "POST /v1/purchases/:uuid/confirm", replayStatuses: []int{200},
	setup: func(t *testing.T, e *Env) scenario {
		w := purchaseSetup(t, e, "9876550002")
		custB := e.Customer(t, e.B, "9876550002")
		p := w.open(t)
		order := p.Str("order_id")
		e.Gateway.SetPayment(gatewayCaptured("pay_route", order, e.Clock.Now()))
		path := "/v1/purchases/" + p.Str("uuid") + "/confirm"
		proof := w.confirmBody(order, "pay_route")
		return scenario{
			call: func(other bool) (Resp, error) {
				if other {
					return e.TryCall(custB, "POST", path, "", proof)
				}
				return e.TryCall(w.cust, "POST", path, "", proof)
			},
			ids: []string{"uuid", "transaction_uuid"}, entries: 1,
			rows: `SELECT count(*) FROM purchase_payments`, wantRows: 1,
		}
	},
}

var purchaseWebhookRoute = moneyRoute{
	route: "POST /v1/webhooks/payments/:provider", replayStatuses: []int{200},
	setup: func(t *testing.T, e *Env) scenario {
		w := purchaseSetup(t, e, "9876550003")
		p := w.open(t)
		body := rzpEvent("payment.captured", payment("pay_hook", p.Str("order_id"), purchaseAmount, e.Clock.Now()))
		return scenario{
			call: func(other bool) (Resp, error) {
				if other { // the same signed body sent to tenant B's host
					return w.webhook(e.B, w.creds.WebhookSecret, body)
				}
				return w.webhook(e.A, w.creds.WebhookSecret, body)
			},
			ids: []string{"status"}, entries: 1, rows: `SELECT count(*) FROM purchase_payments`, wantRows: 1,
		}
	},
}

// retryRefundRoute asks the gateway again for a refund it refused. However often it is sent, one retry is recorded.
var retryRefundRoute = moneyRoute{
	route: "POST /v1/admin/purchases/:uuid/retry-refund", replayStatuses: []int{200},
	setup: func(t *testing.T, e *Env) scenario {
		w := purchaseSetup(t, e, "9876550004")
		ownerA, ownerB := e.Staff(t, e.A, "o@a.test", "owner"), e.Staff(t, e.B, "o@b.test", "owner")
		p := w.open(t)
		e.Gateway.SetRefundErr(gateway.ErrRejected)
		w.mustWebhook(t, rzpEvent("payment.captured", payment("pay_retry", p.Str("order_id"), purchaseAmount-1, e.Clock.Now())))
		e.Events.Settle(t)
		e.Gateway.SetRefundErr(nil)
		path, key := "/v1/admin/purchases/"+p.Str("uuid")+"/retry-refund", Key("retry")
		return scenario{
			call: func(other bool) (Resp, error) {
				if other {
					return e.TryCall(ownerB, "POST", path, key, nil)
				}
				return e.TryCall(ownerA, "POST", path, key, nil)
			},
			ids: []string{"uuid"}, rows: `SELECT count(*) FROM audit_logs WHERE action = 'purchase_refund_retried'`, wantRows: 1,
		}
	},
}
