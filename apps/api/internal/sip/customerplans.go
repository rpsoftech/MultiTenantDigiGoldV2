package sip

// One customer's plans, for the shop's customer page.

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/paging"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sip/sipdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// CustomerPlans lists the plans of a customer the shop names by public uuid, newest first. next is the cursor of the
// following page, empty at the end.
func (s *Service) CustomerPlans(ctx context.Context, customerUUID, cursor string, limit int) (out []SIP, next string, err error) {
	after, err := paging.Parse(cursor)
	if err != nil {
		return nil, "", err
	}
	limit = paging.Limit(limit)
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, "", db.ErrNoTenant
	}
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		customerID, err := auth.CustomerID(ctx, tx, customerUUID)
		if err != nil {
			return err
		}
		rows, err := sipdb.New(tx).CustomerPlansPage(ctx, sipdb.CustomerPlansPageParams{TenantID: tenantID,
			CustomerID: customerID, AfterAt: after.At, AfterUuid: after.UUID, MaxRows: int32(limit + 1)})
		if err != nil {
			return fmt.Errorf("sip: customer plans: %w", err)
		}
		rows, next = paging.Cut(rows, limit, func(r sipdb.CustomerPlansPageRow) paging.Position {
			return paging.Position{At: r.CreatedAt, UUID: r.Uuid}
		})
		for _, r := range rows {
			out = append(out, SIP{UUID: r.Uuid, Metal: r.Metal, AmountPaise: r.AmountPaise,
				Schedule: Schedule{Frequency: r.Frequency, RunTime: r.RunTime, DayOfWeek: int(r.DayOfWeek),
					DayOfMonth: int(r.DayOfMonth)},
				Status: r.Status, FailureCount: int(r.FailureCount), NextRunAt: r.NextRunAt, CreatedAt: r.CreatedAt})
		}
		return nil
	})
	return out, next, err
}

// customerPlans serves GET /admin/customers/:uuid/sips?cursor=&limit= for the owner and the accountant.
func (h handlers) customerPlans(c fiber.Ctx) error {
	limit, _ := strconv.Atoi(c.Query("limit"))
	list, next, err := h.svc.CustomerPlans(c.Context(), c.Params("uuid"), c.Query("cursor"), limit)
	switch {
	case errors.Is(err, auth.ErrCustomerNotFound):
		return httpx.Error(c, fiber.StatusNotFound, "customer_not_found", "customer not found")
	case errors.Is(err, paging.ErrCursor):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_cursor", "cursor is not valid")
	case err != nil:
		return txhttp.Internal(c, h.log, err)
	}
	items := make([]sipJSON, 0, len(list))
	for _, s := range list {
		items = append(items, toJSON(s))
	}
	body := fiber.Map{"items": items}
	if next != "" {
		body["next_cursor"] = next
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.JSON(body)
}
