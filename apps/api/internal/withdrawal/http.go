package withdrawal

import (
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Routes mounts the withdrawal endpoints on the tenant scoped /v1 router.
//
//	GET  /admin/withdrawals           the requests waiting at the counter, for staff
//	GET  /admin/customers/:uuid/withdrawals  one customer's requests, in pages (owner, accountant)
//	POST /withdrawals                 customer asks to redeem and receives a code (Idempotency-Key required)
//	GET  /withdrawals                 a customer's own requests, or the tenant's for staff (?status=)
//	GET  /withdrawals/:uuid           one request
//	POST /withdrawals/:uuid/accept    staff take the request at the counter
//	POST /withdrawals/:uuid/complete  staff enter the customer's code; the wallet is debited
//	POST /withdrawals/:uuid/reject    staff turn the request down
func Routes(r fiber.Router, svc *Service, a *auth.Service) {
	h := handlers{svc: svc, log: svc.Log}
	r.Get("/admin/withdrawals", a.RequireAuth(), a.RequireRole(auth.RoleOwner, auth.RoleCounterStaff, auth.RoleAccountant), h.queue)
	r.Get("/admin/customers/:uuid/withdrawals", a.RequireAuth(), a.RequireRole(auth.RoleOwner, auth.RoleAccountant), h.customerHistory)
	g := r.Group("/withdrawals", a.RequireAuth())
	g.Post("", a.RequireCustomer(), h.create)
	g.Get("", h.list)
	g.Get("/:uuid", h.get)
	staff := a.RequireRole(auth.RoleOwner, auth.RoleCounterStaff)
	g.Post("/:uuid/accept", staff, h.accept)
	g.Post("/:uuid/complete", staff, h.complete)
	g.Post("/:uuid/reject", staff, h.reject)
}

type handlers struct {
	svc *Service
	log *slog.Logger
}

type withdrawalJSON struct {
	UUID            string     `json:"uuid"`
	Status          string     `json:"status"`
	CustomerUUID    string     `json:"customer_uuid"`
	Metal           string     `json:"metal"`
	QuantityMg      int64      `json:"quantity_mg"`
	PayoutType      string     `json:"payout_type"`
	ExpiresAt       time.Time  `json:"expires_at"`
	CreatedAt       time.Time  `json:"created_at"`
	AcceptedAt      *time.Time `json:"accepted_at,omitempty"`
	CompletedAt     *time.Time `json:"completed_at,omitempty"`
	RatePaiseG      *int64     `json:"rate_paise_g,omitempty"`
	ValuePaise      *int64     `json:"value_paise,omitempty"`
	TransactionUUID string     `json:"transaction_uuid,omitempty"`
	Note            string     `json:"note,omitempty"`
	BalanceMg       *int64     `json:"balance_mg,omitempty"`
	// OnHold means the shop is reviewing the request.
	OnHold bool `json:"on_hold"`
	// OTP is present only in the response that created the request.
	OTP string `json:"otp,omitempty"`
}

func toJSON(w Withdrawal) withdrawalJSON {
	return withdrawalJSON{
		UUID: w.UUID, Status: w.Status, CustomerUUID: w.CustomerUUID, Metal: w.Metal, QuantityMg: w.QuantityMg,
		PayoutType: w.PayoutType, ExpiresAt: w.ExpiresAt, CreatedAt: w.CreatedAt, AcceptedAt: w.AcceptedAt,
		CompletedAt: w.CompletedAt, RatePaiseG: w.RatePaiseG, ValuePaise: w.ValuePaise, TransactionUUID: w.TransactionUUID,
		Note: w.Note, BalanceMg: w.BalanceMg, OnHold: w.OnHold, OTP: w.OTP,
	}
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
		Metal      string `json:"metal"`
		QuantityMg int64  `json:"quantity_mg"`
		PayoutType string `json:"payout_type"`
	}
	if c.Bind().JSON(&in) != nil {
		return txhttp.BadBody(c)
	}
	w, err := h.svc.Create(c.Context(), principal(c), CreateInput{Metal: in.Metal, QuantityMg: in.QuantityMg, PayoutType: in.PayoutType, Key: key}, c.IP())
	if err != nil {
		return h.fail(c, err)
	}
	status := fiber.StatusCreated
	if w.Replayed {
		status = fiber.StatusOK
	}
	return c.Status(status).JSON(toJSON(w))
}

func (h handlers) list(c fiber.Ctx) error {
	limit, _ := strconv.Atoi(c.Query("limit"))
	ws, err := h.svc.List(c.Context(), principal(c), c.Query("status"), limit)
	if err != nil {
		return h.fail(c, err)
	}
	out := make([]withdrawalJSON, 0, len(ws))
	for _, w := range ws {
		out = append(out, toJSON(w))
	}
	return c.JSON(fiber.Map{"withdrawals": out})
}

func (h handlers) get(c fiber.Ctx) error {
	w, err := h.svc.Get(c.Context(), principal(c), c.Params("uuid"))
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toJSON(w))
}

func (h handlers) accept(c fiber.Ctx) error {
	w, err := h.svc.Accept(c.Context(), principal(c), c.Params("uuid"), c.IP())
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toJSON(w))
}

func (h handlers) reject(c fiber.Ctx) error {
	var in struct {
		Reason string `json:"reason"`
	}
	if len(c.Body()) > 0 && c.Bind().JSON(&in) != nil {
		return txhttp.BadBody(c)
	}
	w, err := h.svc.Reject(c.Context(), principal(c), c.Params("uuid"), in.Reason, c.IP())
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toJSON(w))
}

func (h handlers) complete(c fiber.Ctx) error {
	var in struct {
		OTP  string `json:"otp"`
		Note string `json:"note"`
	}
	if c.Bind().JSON(&in) != nil || in.OTP == "" {
		return txhttp.BadBody(c)
	}
	w, err := h.svc.Complete(c.Context(), principal(c), c.Params("uuid"), CompleteInput{OTP: in.OTP, Note: in.Note}, c.IP())
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toJSON(w))
}

func (h handlers) fail(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return txhttp.NotFound(c)
	case errors.Is(err, ErrBadRequest):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrKeyConflict):
		return httpx.Error(c, fiber.StatusConflict, "idempotency_key_reused", "this Idempotency-Key was used for a different request")
	case errors.Is(err, ErrInsufficientBalance):
		return httpx.Error(c, fiber.StatusUnprocessableEntity, "insufficient_balance", "not enough balance for this withdrawal")
	case errors.Is(err, ErrNotOpen):
		return httpx.Error(c, fiber.StatusConflict, "not_open", "this request is closed")
	case errors.Is(err, ErrOnHold):
		return httpx.Error(c, fiber.StatusConflict, "on_hold", "this request is on hold until the shop has reviewed it")
	case errors.Is(err, ErrNotAccepted):
		return httpx.Error(c, fiber.StatusConflict, "not_accepted", "accept the request first")
	case errors.Is(err, ErrInvalidOTP):
		return httpx.Error(c, fiber.StatusUnprocessableEntity, "invalid_otp", "wrong code")
	case errors.Is(err, ErrOTPExpired):
		return httpx.Error(c, fiber.StatusGone, "expired", "the request expired, ask the customer to start a new one")
	case errors.Is(err, ErrOTPLocked):
		return httpx.Error(c, fiber.StatusTooManyRequests, "otp_locked", "too many wrong codes, the request was closed")
	case errors.Is(err, auth.ErrForbidden):
		return httpx.Error(c, fiber.StatusForbidden, "forbidden", "not allowed")
	}
	return txhttp.Internal(c, h.log, err)
}
