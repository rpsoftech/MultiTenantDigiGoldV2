package counter

import (
	"errors"
	"log/slog"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Routes mounts the counter credit endpoints on the tenant scoped /v1 router. Only owners and counter staff may use them.
//
//	POST /counter/credits               create a request and send the customer a code (Idempotency-Key required)
//	GET  /counter/credits/:uuid         read a request, with the receipt once confirmed
//	POST /counter/credits/:uuid/confirm enter the customer's code and write the ledger entry
//	POST /counter/credits/:uuid/cancel  withdraw a pending request
//
// It also mounts the routes that add a walk-in customer (walkin_http.go).
func Routes(r fiber.Router, svc *Service, a *auth.Service) {
	h := handlers{svc: svc, log: svc.Log}
	g := r.Group("/counter/credits", a.RequireAuth(), a.RequireRole(auth.RoleOwner, auth.RoleCounterStaff))
	g.Post("", h.create)
	g.Get("/:uuid", h.get)
	g.Post("/:uuid/confirm", h.confirm)
	g.Post("/:uuid/cancel", h.cancel)
	walkInRoutes(r, &WalkIns{Service: svc, Customers: a}, a)
}

type handlers struct {
	svc *Service
	log *slog.Logger
}

type creditJSON struct {
	UUID            string       `json:"uuid"`
	Status          string       `json:"status"`
	CustomerUUID    string       `json:"customer_uuid"`
	Metal           string       `json:"metal"`
	AmountPaise     int64        `json:"amount_paise"`
	DiscountPaise   int64        `json:"discount_paise"`
	PayablePaise    int64        `json:"payable_paise"`
	QuantityMg      int64        `json:"quantity_mg"`
	RatePaiseG      int64        `json:"rate_paise_g"`
	ExpiresAt       time.Time    `json:"expires_at"`
	CreatedAt       time.Time    `json:"created_at"`
	ConfirmedAt     *time.Time   `json:"confirmed_at,omitempty"`
	TransactionUUID string       `json:"transaction_uuid,omitempty"`
	BalanceMg       *int64       `json:"balance_mg,omitempty"`
	Receipt         *receiptJSON `json:"receipt,omitempty"`
}

type receiptJSON struct {
	Reference     string    `json:"reference"`
	IssuedAt      time.Time `json:"issued_at"`
	Metal         string    `json:"metal"`
	QuantityMg    int64     `json:"quantity_mg"`
	RatePaiseG    int64     `json:"rate_paise_g"`
	ValuePaise    int64     `json:"value_paise"`
	DiscountPaise int64     `json:"discount_paise"`
	PaidPaise     int64     `json:"paid_paise"`
	BalanceMg     *int64    `json:"balance_mg,omitempty"`
}

func toJSON(c Credit) creditJSON {
	j := creditJSON{
		UUID: c.UUID, Status: c.Status, CustomerUUID: c.CustomerUUID, Metal: c.Metal, AmountPaise: c.AmountPaise,
		DiscountPaise: c.DiscountPaise, PayablePaise: c.PayablePaise, QuantityMg: c.QuantityMg, RatePaiseG: c.RatePaiseG,
		ExpiresAt: c.ExpiresAt, CreatedAt: c.CreatedAt, ConfirmedAt: c.ConfirmedAt, TransactionUUID: c.TransactionUUID,
		BalanceMg: c.BalanceMg,
	}
	if r, ok := c.Receipt(); ok {
		j.Receipt = &receiptJSON{
			Reference: r.Reference, IssuedAt: r.IssuedAt, Metal: r.Metal, QuantityMg: r.QuantityMg, RatePaiseG: r.RatePaiseG,
			ValuePaise: r.ValuePaise, DiscountPaise: r.DiscountPaise, PaidPaise: r.PaidPaise, BalanceMg: c.BalanceMg,
		}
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
		CustomerUUID  string `json:"customer_uuid"`
		Metal         string `json:"metal"`
		AmountPaise   int64  `json:"amount_paise"`
		DiscountPaise int64  `json:"discount_paise"`
	}
	if c.Bind().JSON(&in) != nil {
		return txhttp.BadBody(c)
	}
	cr, err := h.svc.Create(c.Context(), principal(c), CreateInput{
		CustomerUUID: in.CustomerUUID, Metal: in.Metal, AmountPaise: in.AmountPaise, DiscountPaise: in.DiscountPaise, Key: key,
	}, c.IP())
	if err != nil {
		return h.fail(c, err)
	}
	status := fiber.StatusCreated
	if cr.Replayed {
		status = fiber.StatusOK
	}
	return c.Status(status).JSON(toJSON(cr))
}

func (h handlers) get(c fiber.Ctx) error {
	cr, err := h.svc.Get(c.Context(), c.Params("uuid"))
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toJSON(cr))
}

func (h handlers) confirm(c fiber.Ctx) error {
	var in struct {
		OTP string `json:"otp"`
	}
	if c.Bind().JSON(&in) != nil || in.OTP == "" {
		return txhttp.BadBody(c)
	}
	cr, err := h.svc.Confirm(c.Context(), principal(c), c.Params("uuid"), in.OTP, c.IP())
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toJSON(cr))
}

func (h handlers) cancel(c fiber.Ctx) error {
	cr, err := h.svc.Cancel(c.Context(), principal(c), c.Params("uuid"), c.IP())
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toJSON(cr))
}

func (h handlers) fail(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return txhttp.NotFound(c)
	case errors.Is(err, ErrCustomerNotFound):
		return httpx.Error(c, fiber.StatusNotFound, "customer_not_found", "customer not found")
	case errors.Is(err, ErrBadRequest):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrKeyConflict):
		return httpx.Error(c, fiber.StatusConflict, "idempotency_key_reused", "this Idempotency-Key was used for a different request")
	case errors.Is(err, ErrNotPending):
		return httpx.Error(c, fiber.StatusConflict, "not_pending", "this request is no longer pending")
	case errors.Is(err, ErrInvalidOTP):
		return httpx.Error(c, fiber.StatusUnprocessableEntity, "invalid_otp", "wrong code")
	case errors.Is(err, ErrOTPExpired):
		return httpx.Error(c, fiber.StatusGone, "otp_expired", "the code expired, start a new request")
	case errors.Is(err, ErrOTPLocked):
		return httpx.Error(c, fiber.StatusTooManyRequests, "otp_locked", "too many wrong codes, start a new request")
	case errors.Is(err, ErrDailyCashLimit):
		return httpx.Error(c, fiber.StatusUnprocessableEntity, "daily_cash_limit", "this customer has reached the daily cash limit at the counter")
	case errors.Is(err, ErrSendFailed):
		return httpx.Error(c, fiber.StatusBadGateway, "otp_send_failed", "could not send the code, try again")
	case errors.Is(err, auth.ErrForbidden):
		return httpx.Error(c, fiber.StatusForbidden, "forbidden", "not allowed")
	}
	if out, ok := txhttp.Pricing(c, err); ok {
		return out
	}
	return txhttp.Internal(c, h.log, err)
}
