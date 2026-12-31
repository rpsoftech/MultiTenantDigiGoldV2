package sip

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// DefaultRunTime is the India time of the debit when a customer does not choose one.
const DefaultRunTime = "10:00"

// Routes mounts the signed in customer's own SIPs, and the shop's monitor, on the tenant scoped /v1 router.
//
//	GET  /admin/sips          every plan of the shop, for the owner and the accountant
//	GET  /admin/sips/summary  the debits of today and tomorrow (IST)
//	GET  /admin/customers/:uuid/sips  one customer's plans, in pages
//
//	POST /sips               start a plan (Idempotency-Key required)
//	GET  /sips               the customer's plans, newest first
//	GET  /sips/:uuid         one plan
//	POST /sips/:uuid/pause   stop debits; pausing a paused plan succeeds
//	POST /sips/:uuid/resume  start again from the next scheduled time; resuming an active plan succeeds
//	POST /sips/:uuid/cancel  end the plan; cancelling a cancelled plan succeeds
//
// provider is the payment provider new plans debit through, empty when none is set up. The server picks it: a client
// names neither the provider nor the mandate. Only the fake provider exists; it needs no authorisation step, so the
// server makes its mandate reference from the idempotency key.
func Routes(r fiber.Router, svc *Service, provider string, a *auth.Service) {
	h := handlers{svc: svc, provider: provider, log: svc.Log}
	staff := []any{a.RequireAuth(), a.RequireRole(auth.RoleOwner, auth.RoleAccountant)}
	r.Get("/admin/sips/summary", staff[0], staff[1], h.summary)
	r.Get("/admin/sips", staff[0], staff[1], h.monitor)
	r.Get("/admin/customers/:uuid/sips", staff[0], staff[1], h.customerPlans)
	g := r.Group("/sips", a.RequireAuth(), a.RequireCustomer())
	g.Post("", h.create)
	g.Get("", h.list)
	g.Get("/:uuid", h.get)
	g.Post("/:uuid/pause", h.change((*Service).Pause))
	g.Post("/:uuid/resume", h.change((*Service).Resume))
	g.Post("/:uuid/cancel", h.change((*Service).Cancel))
}

type handlers struct {
	svc      *Service
	provider string
	log      *slog.Logger
}

type sipJSON struct {
	UUID         string     `json:"uuid"`
	Metal        string     `json:"metal"`
	AmountPaise  int64      `json:"amount_paise"`
	Frequency    string     `json:"frequency"`
	RunTime      string     `json:"run_time"`
	DayOfWeek    int        `json:"day_of_week,omitempty"`
	DayOfMonth   int        `json:"day_of_month,omitempty"`
	Status       string     `json:"status"`
	FailureCount int        `json:"failure_count"`
	NextRunAt    *time.Time `json:"next_run_at,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	CancelledAt  *time.Time `json:"cancelled_at,omitempty"`
	CancelReason string     `json:"cancel_reason,omitempty"`
}

func toJSON(s SIP) sipJSON {
	j := sipJSON{
		UUID: s.UUID, Metal: s.Metal, AmountPaise: s.AmountPaise, Frequency: s.Schedule.Frequency, RunTime: s.Schedule.RunTime,
		DayOfWeek: s.Schedule.DayOfWeek, DayOfMonth: s.Schedule.DayOfMonth, Status: s.Status, FailureCount: s.FailureCount,
		CreatedAt: s.CreatedAt, CancelledAt: s.CancelledAt, CancelReason: s.CancelReason,
	}
	// A paused or cancelled plan has no next debit, whatever time it last had.
	if s.Status == StatusActive {
		j.NextRunAt = s.NextRunAt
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
		Metal       string `json:"metal"`
		AmountPaise int64  `json:"amount_paise"`
		Frequency   string `json:"frequency"`
		RunTime     string `json:"run_time"`
		DayOfWeek   int    `json:"day_of_week"`
		DayOfMonth  int    `json:"day_of_month"`
	}
	if c.Bind().JSON(&in) != nil {
		return txhttp.BadBody(c)
	}
	if h.provider == "" {
		return httpx.Error(c, fiber.StatusUnprocessableEntity, "sip_not_available", "this shop cannot take SIP payments yet")
	}
	if in.Frequency == "" {
		in.Frequency = Daily
	}
	if in.RunTime == "" {
		in.RunTime = DefaultRunTime
	}
	s, err := h.svc.Create(c.Context(), principal(c), CreateInput{
		Metal: in.Metal, AmountPaise: in.AmountPaise,
		Schedule: Schedule{Frequency: in.Frequency, RunTime: in.RunTime, DayOfWeek: in.DayOfWeek, DayOfMonth: in.DayOfMonth},
		Provider: h.provider, MandateRef: "fake_mandate_" + key, Key: key,
	}, c.IP())
	if err != nil {
		return h.fail(c, err)
	}
	status := fiber.StatusCreated
	if s.Replayed {
		status = fiber.StatusOK
	}
	return c.Status(status).JSON(toJSON(s))
}

func (h handlers) list(c fiber.Ctx) error {
	list, err := h.svc.List(c.Context(), principal(c))
	if err != nil {
		return h.fail(c, err)
	}
	out := make([]sipJSON, 0, len(list))
	for _, s := range list {
		out = append(out, toJSON(s))
	}
	return c.JSON(fiber.Map{"sips": out})
}

func (h handlers) get(c fiber.Ctx) error {
	s, err := h.svc.Get(c.Context(), principal(c), c.Params("uuid"))
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toJSON(s))
}

func (h handlers) change(do func(*Service, context.Context, auth.Principal, string, string) (SIP, error)) fiber.Handler {
	return func(c fiber.Ctx) error {
		s, err := do(h.svc, c.Context(), principal(c), c.Params("uuid"), c.IP())
		if err != nil {
			return h.fail(c, err)
		}
		return c.JSON(toJSON(s))
	}
}

func (h handlers) fail(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return txhttp.NotFound(c)
	case errors.Is(err, ErrBadRequest):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrKeyConflict):
		return httpx.Error(c, fiber.StatusConflict, "idempotency_key_reused", "this Idempotency-Key was used for a different request")
	case errors.Is(err, ErrBadState):
		return httpx.Error(c, fiber.StatusConflict, "bad_state", "this plan cannot be changed that way")
	case errors.Is(err, auth.ErrForbidden):
		return httpx.Error(c, fiber.StatusForbidden, "forbidden", "not allowed")
	}
	return txhttp.Internal(c, h.log, err)
}
