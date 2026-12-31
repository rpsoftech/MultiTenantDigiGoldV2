package withdrawal

import (
	"context"
	"fmt"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/withdrawal/withdrawaldb"
)

// MaxQueue is the most requests one read of the queue returns.
const MaxQueue = 200

// Queued is a request waiting at the counter.
type Queued struct {
	UUID          string     `json:"uuid"`
	Status        string     `json:"status"`
	Metal         string     `json:"metal"`
	QuantityMg    int64      `json:"quantity_mg"`
	PayoutType    string     `json:"payout_type"`
	CustomerUUID  string     `json:"customer_uuid"`
	CustomerName  string     `json:"customer_name"`
	CustomerPhone string     `json:"customer_phone"`
	CreatedAt     time.Time  `json:"created_at"`
	ExpiresAt     time.Time  `json:"expires_at"`
	AcceptedAt    *time.Time `json:"accepted_at,omitempty"`
	// OnHold means staff cannot accept or complete it until the shop has reviewed it.
	OnHold bool `json:"on_hold"`
}

// Queue lists the open, unexpired requests of the tenant, oldest first. more reports whether some were left out.
// p decides how phone numbers read.
func (s *Service) Queue(ctx context.Context, p auth.Principal) (out []Queued, more bool, err error) {
	out = []Queued{}
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := withdrawaldb.New(tx).WithdrawalQueue(ctx, withdrawaldb.WithdrawalQueueParams{Now: s.now(), MaxRows: MaxQueue + 1})
		if err != nil {
			return err
		}
		if len(rows) > MaxQueue {
			rows, more = rows[:MaxQueue], true
		}
		for _, r := range rows {
			q := Queued{UUID: r.Uuid, Status: r.Status, Metal: r.Metal, QuantityMg: r.QuantityMg, PayoutType: r.PayoutType,
				CustomerUUID: r.CustomerUuid, CustomerName: r.CustomerName, CustomerPhone: auth.PhoneFor(p, r.CustomerPhone),
				CreatedAt: r.CreatedAt, ExpiresAt: r.OtpExpiresAt, AcceptedAt: r.AcceptedAt}
			out = append(out, q)
		}
		if s.Risk == nil || len(out) == 0 {
			return nil
		}
		ids := make([]string, len(out))
		for i, q := range out {
			ids[i] = q.UUID
		}
		held, err := s.Risk.HeldAmong(ctx, tx, ids)
		if err != nil {
			return err
		}
		for i := range out {
			out[i].OnHold = held[out[i].UUID]
		}
		return nil
	})
	if err != nil {
		return nil, false, fmt.Errorf("withdrawal: queue: %w", err)
	}
	return out, more, nil
}

func (h handlers) queue(c fiber.Ctx) error {
	p, _ := auth.PrincipalFrom(c.Context())
	list, more, err := h.svc.Queue(c.Context(), p)
	if err != nil {
		return h.fail(c, err)
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.JSON(fiber.Map{"items": list, "more": more})
}
