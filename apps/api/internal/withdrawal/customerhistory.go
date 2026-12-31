package withdrawal

// One customer's redemption requests, for the shop's customer page.

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/paging"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/withdrawal/withdrawaldb"
)

// HistoryItem is one request of a customer. It carries no code and nothing about it.
type HistoryItem struct {
	UUID        string     `json:"uuid"`
	Status      string     `json:"status"`
	Metal       string     `json:"metal"`
	QuantityMg  int64      `json:"quantity_mg"`
	PayoutType  string     `json:"payout_type"`
	CreatedAt   time.Time  `json:"created_at"`
	CompletedAt *time.Time `json:"completed_at,omitempty"`
}

// HistoryPage is a page of a customer's requests, newest first. NextCursor is empty on the last page.
type HistoryPage struct {
	Items      []HistoryItem `json:"items"`
	NextCursor string        `json:"next_cursor,omitempty"`
}

// CustomerHistory lists the requests of a customer the shop names by public uuid.
func (s *Service) CustomerHistory(ctx context.Context, customerUUID, cursor string, limit int) (HistoryPage, error) {
	after, err := paging.Parse(cursor)
	if err != nil {
		return HistoryPage{}, err
	}
	limit = paging.Limit(limit)
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return HistoryPage{}, db.ErrNoTenant
	}
	page := HistoryPage{Items: []HistoryItem{}}
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		customerID, err := auth.CustomerID(ctx, tx, customerUUID)
		if err != nil {
			return err
		}
		rows, err := withdrawaldb.New(tx).CustomerWithdrawalsPage(ctx, withdrawaldb.CustomerWithdrawalsPageParams{
			TenantID: tenantID, CustomerID: customerID, Now: s.now(), AfterAt: after.At, AfterUuid: after.UUID,
			MaxRows: int32(limit + 1)})
		if err != nil {
			return fmt.Errorf("withdrawal: customer history: %w", err)
		}
		rows, page.NextCursor = paging.Cut(rows, limit, func(r withdrawaldb.CustomerWithdrawalsPageRow) paging.Position {
			return paging.Position{At: r.CreatedAt, UUID: r.Uuid}
		})
		for _, r := range rows {
			page.Items = append(page.Items, HistoryItem{UUID: r.Uuid, Status: r.Status, Metal: r.Metal,
				QuantityMg: r.QuantityMg, PayoutType: r.PayoutType, CreatedAt: r.CreatedAt, CompletedAt: r.CompletedAt})
		}
		return nil
	})
	if err != nil {
		return HistoryPage{}, err
	}
	return page, nil
}

// customerHistory serves GET /admin/customers/:uuid/withdrawals?cursor=&limit= for the owner and the accountant.
func (h handlers) customerHistory(c fiber.Ctx) error {
	limit, _ := strconv.Atoi(c.Query("limit"))
	page, err := h.svc.CustomerHistory(c.Context(), c.Params("uuid"), c.Query("cursor"), limit)
	switch {
	case errors.Is(err, auth.ErrCustomerNotFound):
		return httpx.Error(c, fiber.StatusNotFound, "customer_not_found", "customer not found")
	case errors.Is(err, paging.ErrCursor):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_cursor", "cursor is not valid")
	case err != nil:
		return txhttp.Internal(c, h.log, err)
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.JSON(page)
}
