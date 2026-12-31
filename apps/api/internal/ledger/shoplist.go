package ledger

// The shop's transaction list and a customer's balances, for the screens. The CSV export is in report.go.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger/reportdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/paging"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// ErrBadFilter is a filter of the transaction list that names no known value.
var ErrBadFilter = errors.New("ledger: bad transaction filter")

// TransactionFilter selects movements. Empty fields match everything. From and To are IST days, both included.
type TransactionFilter struct {
	From, To     string
	Type         string
	Metal        string
	CustomerUUID string
	Cursor       string
	Limit        int
}

// ListedCustomerRef names the customer of a listed movement. The phone number is masked.
type ListedCustomerRef struct {
	UUID        string `json:"uuid"`
	Name        string `json:"name"`
	PhoneMasked string `json:"phone_masked"`
}

// ListedTransaction is one movement as the list shows it. A withdrawal is a weight, so it has no amount and no rate.
type ListedTransaction struct {
	UUID        string            `json:"uuid"`
	Type        string            `json:"type"`
	Metal       string            `json:"metal"`
	QuantityMg  int64             `json:"quantity_mg"`
	AmountPaise *int64            `json:"amount_paise,omitempty"`
	RatePaiseG  *int64            `json:"rate_paise_g,omitempty"`
	PaymentMode string            `json:"payment_mode,omitempty"`
	Reversed    bool              `json:"reversed"`
	CreatedAt   time.Time         `json:"created_at"`
	Customer    ListedCustomerRef `json:"customer"`
}

// TransactionPage is a page of the list, newest first. NextCursor is empty on the last page.
type TransactionPage struct {
	Items      []ListedTransaction `json:"items"`
	NextCursor string              `json:"next_cursor,omitempty"`
}

// ListTransactions reads one page of the shop's movements. A customer the shop does not have gives an empty page.
func (r Reader) ListTransactions(ctx context.Context, f TransactionFilter) (TransactionPage, error) {
	switch f.Type {
	case "", "buy_online", "buy_counter", "sip_buy", TypeWithdrawal, "adjustment":
	default:
		return TransactionPage{}, fmt.Errorf("%w: type", ErrBadFilter)
	}
	switch f.Metal {
	case "", "gold", "silver":
	default:
		return TransactionPage{}, fmt.Errorf("%w: metal", ErrBadFilter)
	}
	since, until, err := paging.Days(f.From, f.To)
	if err != nil {
		return TransactionPage{}, err
	}
	after, err := paging.Parse(f.Cursor)
	if err != nil {
		return TransactionPage{}, err
	}
	limit := paging.Limit(f.Limit)
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return TransactionPage{}, db.ErrNoTenant
	}
	page := TransactionPage{Items: []ListedTransaction{}}
	err = r.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var customerID int64
		if f.CustomerUUID != "" {
			id, err := auth.CustomerID(ctx, tx, f.CustomerUUID)
			if errors.Is(err, auth.ErrCustomerNotFound) {
				return nil
			}
			if err != nil {
				return err
			}
			customerID = id
		}
		rows, err := reportdb.New(tx).ListTransactions(ctx, reportdb.ListTransactionsParams{TenantID: tenantID,
			Since: since, Until: until, AfterAt: after.At, AfterUuid: after.UUID, Type: f.Type, Metal: f.Metal,
			CustomerID: customerID, MaxRows: int32(limit + 1)})
		if err != nil {
			return fmt.Errorf("ledger: list transactions: %w", err)
		}
		rows, page.NextCursor = paging.Cut(rows, limit, func(t reportdb.ListTransactionsRow) paging.Position {
			return paging.Position{At: t.CreatedAt, UUID: t.Uuid}
		})
		ids := make([]int64, 0, len(rows))
		for _, t := range rows {
			ids = append(ids, t.CustomerID)
		}
		contacts, err := auth.CustomerContacts(ctx, tx, ids)
		if err != nil {
			return err
		}
		for _, t := range rows {
			c := contacts[t.CustomerID]
			item := ListedTransaction{UUID: t.Uuid, Type: t.Type, Metal: t.Metal, QuantityMg: t.QuantityMg,
				PaymentMode: t.PaymentMode, Reversed: t.Reversed, CreatedAt: t.CreatedAt,
				Customer: ListedCustomerRef{UUID: c.UUID, Name: c.Name, PhoneMasked: auth.MaskPhone(c.Phone)}}
			// As in the export: a withdrawal has no money, older ones keep their values.
			if t.Type != TypeWithdrawal || t.RatePaiseG != 0 {
				item.AmountPaise, item.RatePaiseG = &t.AmountPaise, &t.RatePaiseG
			}
			page.Items = append(page.Items, item)
		}
		return nil
	})
	if err != nil {
		return TransactionPage{}, err
	}
	return page, nil
}

// CustomerHoldings reads the balances of a customer the shop names by public uuid.
func (r Reader) CustomerHoldings(ctx context.Context, customerUUID string) (Holdings, error) {
	var h Holdings
	err := r.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		id, err := auth.CustomerID(ctx, tx, customerUUID)
		if err != nil {
			return err
		}
		if h.GoldMg, err = BalanceFor(ctx, tx, id, "gold"); err != nil {
			return err
		}
		h.SilverMg, err = BalanceFor(ctx, tx, id, "silver")
		return err
	})
	return h, err
}

// shopListRoutes mounts the list and the balances for the owner and the accountant.
//
//	GET /admin/transactions?from=&to=&type=&metal=&customer=&cursor=&limit=   movements, newest first
//	GET /admin/customers/:uuid/balances                                       a customer's gold and silver
func shopListRoutes(r fiber.Router, rd Reader, log *slog.Logger, signedIn, reader fiber.Handler) {
	r.Get("/admin/transactions", signedIn, reader, func(c fiber.Ctx) error {
		limit, _ := strconv.Atoi(c.Query("limit"))
		page, err := rd.ListTransactions(c.Context(), TransactionFilter{From: c.Query("from"), To: c.Query("to"),
			Type: c.Query("type"), Metal: c.Query("metal"), CustomerUUID: c.Query("customer"), Cursor: c.Query("cursor"),
			Limit: limit})
		switch {
		case errors.Is(err, paging.ErrCursor):
			return httpx.Error(c, fiber.StatusBadRequest, "bad_cursor", "cursor is not valid")
		case errors.Is(err, ErrBadFilter), errors.Is(err, paging.ErrDates):
			return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "a filter is not valid")
		case err != nil:
			return txhttp.Internal(c, log, err)
		}
		c.Set(fiber.HeaderCacheControl, "no-store")
		return c.JSON(page)
	})
	r.Get("/admin/customers/:uuid/balances", signedIn, reader, func(c fiber.Ctx) error {
		h, err := rd.CustomerHoldings(c.Context(), c.Params("uuid"))
		if errors.Is(err, auth.ErrCustomerNotFound) {
			return httpx.Error(c, fiber.StatusNotFound, "customer_not_found", "customer not found")
		}
		if err != nil {
			return txhttp.Internal(c, log, err)
		}
		c.Set(fiber.HeaderCacheControl, "no-store")
		return c.JSON(fiber.Map{"gold_mg": h.GoldMg, "silver_mg": h.SilverMg})
	})
}
