package vendorbuy

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/vendorbuy/vendorbuydb"
)

// Page sizes of the order list.
const (
	DefaultListLimit = 50
	MaxListLimit     = 100
)

var (
	// ErrBadRequest is a cursor that is not one.
	ErrBadRequest = errors.New("vendorbuy: bad request")
	// ErrNotFound is an order the shop does not have.
	ErrNotFound = errors.New("vendorbuy: order not found")
	// ErrNotFailed is a retry of an order that is waiting or bought: there is nothing to send again.
	ErrNotFailed = errors.New("vendorbuy: the order has not failed")
)

// StaffOrder is an order as the shop's staff see it. It names the sale and never the customer.
type StaffOrder struct {
	UUID            string
	TransactionUUID string
	Metal           string
	QuantityMg      int64
	Status          string // pending, confirmed, failed
	Attempts        int32
	ErrorCode       string // why the last try did not buy, empty when unknown or not tried
	CreatedAt       time.Time
}

// OpenOrders is one page of the orders not bought yet, with the number of all of them.
type OpenOrders struct {
	Items   []StaffOrder
	Next    string // the cursor of the next page, empty at the end
	Waiting int64
	Failed  int64
}

func staffOrder(r vendorbuydb.GetOrderRow) StaffOrder {
	o := StaffOrder{UUID: r.Uuid, TransactionUUID: r.TransactionUuid, Metal: r.Metal, QuantityMg: r.QuantityMg,
		Status: r.Status, Attempts: r.Attempts, ErrorCode: r.ErrorCode, CreatedAt: r.CreatedAt}
	// Orders that failed before the code was stored.
	if o.Status == "failed" && o.ErrorCode == "" {
		o.ErrorCode = codeRefused
	}
	return o
}

// ListOpen returns the shop's waiting and failed orders, newest first. cursor is the uuid of the last order of the
// page before, empty for the first page. The tenant comes from ctx.
func (s *Service) ListOpen(ctx context.Context, limit int, cursor string) (OpenOrders, error) {
	out := OpenOrders{Items: []StaffOrder{}}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return out, db.ErrNoTenant
	}
	var before *string
	if cursor != "" {
		if !txhttp.ValidUUID(cursor) {
			return out, fmt.Errorf("%w: cursor", ErrBadRequest)
		}
		before = &cursor
	}
	if limit <= 0 {
		limit = DefaultListLimit
	}
	limit = min(limit, MaxListLimit)
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := vendorbuydb.New(tx)
		rows, err := q.ListOpenOrders(ctx, vendorbuydb.ListOpenOrdersParams{TenantID: tenantID, BeforeUuid: before, MaxRows: int32(limit + 1)})
		if err != nil {
			return err
		}
		if len(rows) > limit {
			rows = rows[:limit]
			out.Next = rows[limit-1].Uuid
		}
		for _, r := range rows {
			out.Items = append(out.Items, staffOrder(vendorbuydb.GetOrderRow{Uuid: r.Uuid, TransactionUuid: r.TransactionUuid,
				Metal: r.Metal, QuantityMg: r.QuantityMg, Status: r.Status, Attempts: r.Attempts, ErrorCode: r.ErrorCode, CreatedAt: r.CreatedAt}))
		}
		n, err := q.CountOpenOrders(ctx, tenantID)
		out.Waiting, out.Failed = n.Waiting, n.Failed
		return err
	})
	return out, err
}

// Retry puts a failed order back in the queue. The job sends it with the same key towards the vendor, built from the
// sale, so the vendor cannot fill it twice, and the vendor prices it as any late order. It is safe to repeat: the
// key of the last retry changes nothing, and two retries at once take turns, the second finding the order waiting.
// A platform user acting for the shop is allowed, and the audit row names them.
func (s *Service) Retry(ctx context.Context, p auth.Principal, orderUUID, key, ip string) (StaffOrder, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return StaffOrder{}, db.ErrNoTenant
	}
	if p.Type != auth.SubjectStaff || p.Role != auth.RoleOwner {
		return StaffOrder{}, auth.ErrForbidden
	}
	if !txhttp.ValidUUID(orderUUID) {
		return StaffOrder{}, ErrNotFound
	}
	now := s.now()
	var out StaffOrder
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := vendorbuydb.New(tx)
		o, err := q.LockOrderForRetry(ctx, vendorbuydb.LockOrderForRetryParams{TenantID: tenantID, Uuid: orderUUID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if o.RetryKey == nil || *o.RetryKey != key { // else this retry was taken already
			if o.Status != "failed" {
				return ErrNotFailed
			}
			n, err := q.RetryOrder(ctx, vendorbuydb.RetryOrderParams{Now: now, RetryKey: key, ID: o.ID, TenantID: tenantID})
			if err != nil {
				return fmt.Errorf("vendorbuy: retry: %w", err)
			}
			if n != 1 {
				return ErrNotFailed
			}
			if err := audit.Append(ctx, tx, tenantID, now, audit.Entry{
				ActorType: "staff", ActorID: p.StaffID, Action: "vendor_order_retried", Entity: "vendor_order", EntityID: o.ID, IP: ip,
				Detail: map[string]any{"order": orderUUID, "transaction": o.TransactionUuid, "metal": o.Metal,
					"quantity_mg": o.QuantityMg, "attempts": o.Attempts}}); err != nil {
				return err
			}
		}
		row, err := q.GetOrder(ctx, vendorbuydb.GetOrderParams{TenantID: tenantID, Uuid: orderUUID})
		out = staffOrder(row)
		return err
	})
	if err != nil {
		return StaffOrder{}, err
	}
	return out, nil
}
