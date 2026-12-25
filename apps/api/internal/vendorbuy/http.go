package vendorbuy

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

// Routes mounts the staff routes of the vendor orders on the tenant scoped /v1 router.
//
//	GET  /admin/vendor-orders              owner, accountant: waiting and failed orders (limit, cursor)
//	POST /admin/vendor-orders/:uuid/retry  owner: send a failed order again (Idempotency-Key required)
func Routes(r fiber.Router, svc *Service, a *auth.Service) {
	h := handlers{svc: svc, log: svc.Log}
	g := r.Group("/admin/vendor-orders", a.RequireAuth())
	g.Get("", a.RequireRole(auth.RoleOwner, auth.RoleAccountant), h.list)
	g.Post("/:uuid/retry", a.RequireRole(auth.RoleOwner), h.retry)
}

type handlers struct {
	svc *Service
	log *slog.Logger
}

type orderJSON struct {
	UUID            string    `json:"uuid"`
	TransactionUUID string    `json:"transaction_uuid"`
	Metal           string    `json:"metal"`
	QuantityMg      int64     `json:"quantity_mg"`
	Status          string    `json:"status"`
	Attempts        int32     `json:"attempts"`
	ErrorCode       string    `json:"error_code,omitempty"`
	CreatedAt       time.Time `json:"created_at"`
}

func toJSON(o StaffOrder) orderJSON {
	return orderJSON{UUID: o.UUID, TransactionUUID: o.TransactionUUID, Metal: o.Metal, QuantityMg: o.QuantityMg,
		Status: o.Status, Attempts: o.Attempts, ErrorCode: o.ErrorCode, CreatedAt: o.CreatedAt}
}

func (h handlers) list(c fiber.Ctx) error {
	limit := 0 // the default
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxListLimit {
			return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "limit is not valid")
		}
		limit = n
	}
	page, err := h.svc.ListOpen(c.Context(), limit, c.Query("cursor"))
	if err != nil {
		return h.fail(c, err)
	}
	items := []orderJSON{}
	for _, o := range page.Items {
		items = append(items, toJSON(o))
	}
	body := fiber.Map{"items": items, "counts": fiber.Map{"waiting": page.Waiting, "failed": page.Failed}}
	if page.Next != "" {
		body["next_cursor"] = page.Next
	}
	return c.JSON(body)
}

func (h handlers) retry(c fiber.Ctx) error {
	key, ok := txhttp.IdempotencyKey(c)
	if !ok {
		return txhttp.MissingKey(c)
	}
	p, _ := auth.PrincipalFrom(c.Context())
	o, err := h.svc.Retry(c.Context(), p, c.Params("uuid"), key, c.IP())
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toJSON(o))
}

func (h handlers) fail(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return txhttp.NotFound(c)
	case errors.Is(err, ErrBadRequest):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrNotFailed):
		return httpx.Error(c, fiber.StatusConflict, "vendor_order_not_failed", "only a failed order can be sent again")
	case errors.Is(err, auth.ErrForbidden):
		return httpx.Error(c, fiber.StatusForbidden, "forbidden", "not allowed")
	}
	return txhttp.Internal(c, h.log, err)
}
