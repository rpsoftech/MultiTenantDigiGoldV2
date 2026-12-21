package purchase

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Routes mounts the purchase endpoints on the tenant scoped /v1 router.
//
//	POST /purchases                    customer: price, lock and open a gateway order (Idempotency-Key required)
//	GET  /purchases/:uuid              customer: read one of their purchases
//	POST /purchases/:uuid/confirm      customer: hand over the checkout's payment proof
//	POST /webhooks/payments/:provider  the gateway: payment and refund events, signed with the tenant's webhook secret
//
// The webhook has no sign in. The tenant is the one that owns the request host, and the signature is checked with
// that tenant's own webhook secret.
func Routes(r fiber.Router, svc *Service, a *auth.Service) {
	h := handlers{svc: svc, log: svc.Log}
	g := r.Group("/purchases", a.RequireAuth(), a.RequireCustomer())
	g.Post("", h.create)
	g.Get("/:uuid", h.get)
	g.Post("/:uuid/confirm", h.confirm)
	r.Post("/webhooks/payments/:provider", h.webhook)
}

type handlers struct {
	svc *Service
	log *slog.Logger
}

type paymentJSON struct {
	UUID        string `json:"uuid"`
	Status      string `json:"status"`
	AmountPaise int64  `json:"amount_paise"`
	Reason      string `json:"reason,omitempty"`
}

type purchaseJSON struct {
	UUID            string        `json:"uuid"`
	State           string        `json:"state"`
	Metal           string        `json:"metal"`
	PriceMode       string        `json:"price_mode"`
	AmountPaise     int64         `json:"amount_paise"`
	QuantityMg      int64         `json:"quantity_mg"`
	RatePaiseG      int64         `json:"rate_paise_g"`
	LockExpiresAt   time.Time     `json:"lock_expires_at"`
	CreatedAt       time.Time     `json:"created_at"`
	Provider        string        `json:"provider"`
	OrderID         string        `json:"order_id,omitempty"`
	CheckoutKey     string        `json:"checkout_key,omitempty"`
	TransactionUUID string        `json:"transaction_uuid,omitempty"`
	PaidAt          *time.Time    `json:"paid_at,omitempty"`
	Payments        []paymentJSON `json:"payments"`
}

func toJSON(p Purchase) purchaseJSON {
	j := purchaseJSON{
		UUID: p.UUID, State: p.State, Metal: p.Metal, PriceMode: p.PriceMode, AmountPaise: p.AmountPaise, QuantityMg: p.QuantityMg,
		RatePaiseG: p.RatePaiseG, LockExpiresAt: p.LockExpiresAt, CreatedAt: p.CreatedAt, Provider: p.Provider, OrderID: p.OrderID,
		CheckoutKey: p.CheckoutKey, TransactionUUID: p.TransactionUUID, PaidAt: p.PaidAt, Payments: []paymentJSON{},
	}
	for _, x := range p.Payments {
		j.Payments = append(j.Payments, paymentJSON{UUID: x.UUID, Status: x.Status, AmountPaise: x.AmountPaise, Reason: x.Reason})
	}
	return j
}

func principal(c fiber.Ctx) auth.Principal {
	p, _ := auth.PrincipalFrom(c.Context())
	return p
}

func (h handlers) create(c fiber.Ctx) error {
	key, ok := txhttp.IdempotencyKey(c)
	if !ok {
		return txhttp.MissingKey(c)
	}
	var in struct {
		Metal               string `json:"metal"`
		AmountPaise         int64  `json:"amount_paise"`
		QuantityMg          int64  `json:"quantity_mg"`
		DisplayedRatePaiseG int64  `json:"displayed_rate_paise_g"`
	}
	if c.Bind().JSON(&in) != nil {
		return txhttp.BadBody(c)
	}
	p, err := h.svc.Create(c.Context(), principal(c), CreateInput{
		Metal: in.Metal, AmountPaise: in.AmountPaise, QuantityMg: in.QuantityMg, DisplayedRatePaiseG: in.DisplayedRatePaiseG, Key: key,
	}, c.IP())
	if err != nil {
		return h.fail(c, err)
	}
	status := fiber.StatusCreated
	if p.Replayed {
		status = fiber.StatusOK
	}
	return c.Status(status).JSON(toJSON(p))
}

func (h handlers) get(c fiber.Ctx) error {
	p, err := h.svc.Get(c.Context(), principal(c), c.Params("uuid"))
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toJSON(p))
}

func (h handlers) confirm(c fiber.Ctx) error {
	var in struct {
		PaymentID string `json:"payment_id"`
		Signature string `json:"signature"`
	}
	if c.Bind().JSON(&in) != nil || in.PaymentID == "" || in.Signature == "" {
		return txhttp.BadBody(c)
	}
	p, err := h.svc.Confirm(c.Context(), principal(c), c.Params("uuid"), Proof{PaymentID: in.PaymentID, Signature: in.Signature}, c.IP())
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toJSON(p))
}

func (h handlers) webhook(c fiber.Ctx) error {
	hdr := http.Header{}
	for k, vs := range c.GetReqHeaders() {
		for _, v := range vs {
			hdr.Add(k, v)
		}
	}
	body := append([]byte(nil), c.Body()...)
	res, err := h.svc.HandleWebhook(c.Context(), c.Params("provider"), hdr, body, c.IP())
	switch {
	case errors.Is(err, ErrWebhookRejected), errors.Is(err, db.ErrNoTenant):
		return httpx.Error(c, fiber.StatusUnauthorized, "invalid_webhook", "webhook rejected")
	case err != nil:
		return txhttp.Internal(c, h.log, err)
	}
	return c.JSON(fiber.Map{"status": string(res)})
}

func (h handlers) fail(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return txhttp.NotFound(c)
	case errors.Is(err, ErrBadRequest):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrKeyConflict):
		return httpx.Error(c, fiber.StatusConflict, "idempotency_key_reused", "this Idempotency-Key was used for a different request")
	case errors.Is(err, ErrNotConfigured):
		return httpx.Error(c, fiber.StatusUnprocessableEntity, "payment_not_configured", "this shop has not set up online payments")
	case errors.Is(err, ErrProvider):
		return httpx.Error(c, fiber.StatusServiceUnavailable, "payment_provider_unavailable", "online payments are not available right now")
	case errors.Is(err, ErrPriceMoved):
		return httpx.Error(c, fiber.StatusConflict, "price_moved", "the price moved, refresh and try again")
	case errors.Is(err, ErrLockExpired):
		return httpx.Error(c, fiber.StatusGone, "lock_expired", "the price lock expired, start again")
	case errors.Is(err, ErrBadProof):
		return httpx.Error(c, fiber.StatusUnprocessableEntity, "bad_payment_proof", "the payment proof does not match this purchase")
	case errors.Is(err, ErrGateway):
		return httpx.Error(c, fiber.StatusBadGateway, "gateway_unavailable", "the payment gateway is not answering, try again")
	case errors.Is(err, ErrUnknownOrder), errors.Is(err, ErrPaymentMismatch):
		return txhttp.NotFound(c)
	case errors.Is(err, auth.ErrForbidden):
		return httpx.Error(c, fiber.StatusForbidden, "forbidden", "not allowed")
	}
	if out, ok := txhttp.Pricing(c, err); ok {
		return out
	}
	return txhttp.Internal(c, h.log, err)
}
