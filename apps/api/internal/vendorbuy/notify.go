package vendorbuy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/vendorbuy/vendorbuydb"
)

// EventOrderFailed tells one owner that an order failed. Its payload is two ids.
const EventOrderFailed = "vendor.order_failed"

type orderFailed struct {
	OrderUUID string `json:"order_uuid"`
	StaffUUID string `json:"staff_uuid"`
}

// Owners finds the owners of the transaction's shop. auth.Owners is one.
type Owners interface {
	ActiveOwners(ctx context.Context, tx pgx.Tx) ([]string, error)
	// ActiveOwnerEmail is empty when the account is no longer an active owner.
	ActiveOwnerEmail(ctx context.Context, tx pgx.Tx, staffUUID string) (string, error)
}

// Shops names the shop in a message. tenancy.PGStore is one.
type Shops interface {
	ByID(ctx context.Context, id int64) (tenancy.Tenant, error)
}

// tellOwners saves one event for each owner in the caller's transaction, so a message that fails for one owner is
// tried again without a second one to the others.
func (s *Service) tellOwners(ctx context.Context, tx pgx.Tx, tenantID int64, orderUUID string) ([]events.Ref, error) {
	if s.Owners == nil {
		return nil, nil
	}
	owners, err := s.Owners.ActiveOwners(ctx, tx)
	if err != nil {
		return nil, err
	}
	var refs []events.Ref
	for _, staff := range owners {
		ref, err := events.Save(ctx, tx, tenantID, EventOrderFailed, orderFailed{OrderUUID: orderUUID, StaffUUID: staff})
		if err != nil {
			return nil, err
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

// FailedMailer handles EventOrderFailed in the worker. Staff accounts have an email address and no phone number, so
// the message goes by email. Providers are tried in order while one answers notify.ErrProviderUnavailable.
type FailedMailer struct {
	DB        *db.Pool
	Owners    Owners
	Shops     Shops
	Providers []notify.Provider
	Log       *slog.Logger
}

// Register adds the handler to the consumer.
func (h FailedMailer) Register(c *events.Consumer) {
	c.Handle(EventOrderFailed, events.Handler{Run: h.run, Policy: events.PolicyMoney})
}

func (h FailedMailer) run(ctx context.Context, ev events.Event) error {
	var p orderFailed
	if err := json.Unmarshal(ev.Payload, &p); err != nil || p.OrderUUID == "" || p.StaffUUID == "" {
		return events.Permanent(errors.New("vendorbuy: bad order failed payload"))
	}
	shop, err := h.Shops.ByID(ctx, ev.TenantID)
	if err != nil {
		return fmt.Errorf("vendorbuy: shop: %w", err)
	}
	var (
		email string
		o     vendorbuydb.GetOrderRow
	)
	err = h.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if email, err = h.Owners.ActiveOwnerEmail(ctx, tx, p.StaffUUID); err != nil || email == "" {
			return err
		}
		o, err = vendorbuydb.New(tx).GetOrder(ctx, vendorbuydb.GetOrderParams{TenantID: ev.TenantID, Uuid: p.OrderUUID})
		return err
	})
	if err != nil {
		return fmt.Errorf("vendorbuy: load notice: %w", err)
	}
	if email == "" {
		return nil
	}
	_, _, err = notify.SendWithFailover(ctx, h.Providers, notify.Message{
		ID: ev.UUID, Kind: "vendor_order_failed", To: notify.Recipient{Email: email}, FromName: shop.Name,
		Content: notify.Content{Subject: shop.Name + ": a vendor order failed", Text: strings.Join([]string{
			"The vendor refused the order for " + notify.Grams(o.QuantityMg) + " of " + o.Metal + " of a sale at " + shop.Name +
				" (sale " + o.TransactionUuid + ").",
			"Until the order is filled, the shop carries the rate risk of this sale.",
			"Sign in to the shop admin and open Vendor orders. When the cause is fixed, the owner can send the order again.",
		}, "\n\n")},
	})
	if errors.Is(err, notify.ErrPermanent) {
		return events.Permanent(fmt.Errorf("vendorbuy: send notice: %w", err))
	}
	if err != nil {
		return fmt.Errorf("vendorbuy: send notice: %w", err)
	}
	return nil
}
