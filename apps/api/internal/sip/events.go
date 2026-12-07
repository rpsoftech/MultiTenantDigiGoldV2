package sip

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sip/sipdb"
)

// Register adds the handlers that turn SIP events into customer notices. Handlers run in the tenant scoped context the
// consumer gives them, are idempotent where they can be (a duplicate delivery repeats a notice at worst), and never
// change money.
func Register(c *events.Consumer, n Notifier, pool *db.Pool, log *slog.Logger) {
	h := &handler{n: n, pool: pool, log: log}
	for _, t := range []string{EventReminder, EventSucceeded, EventFailed} {
		c.Handle(t, events.Handler{Run: h.run(t)})
	}
	c.Handle(EventCancelled, events.Handler{Run: h.cancelled})
}

type handler struct {
	n    Notifier
	pool *db.Pool
	log  *slog.Logger
}

type eventPayload struct {
	SIPUUID string `json:"sip_uuid"`
	RunUUID string `json:"run_uuid"`
	Reason  string `json:"reason"`
}

func decode(ev events.Event) (eventPayload, error) {
	var p eventPayload
	if err := json.Unmarshal(ev.Payload, &p); err != nil {
		return p, events.Permanent(fmt.Errorf("sip: bad payload: %w", err))
	}
	if _, err := uuid.Parse(p.SIPUUID); err != nil {
		return p, events.Permanent(fmt.Errorf("sip: bad sip id: %w", err))
	}
	return p, nil
}

func (h *handler) run(eventType string) func(ctx context.Context, ev events.Event) error {
	kinds := map[string]string{EventReminder: KindReminder, EventSucceeded: KindSuccess, EventFailed: KindFailure}
	return func(ctx context.Context, ev events.Event) error {
		p, err := decode(ev)
		if err != nil {
			return err
		}
		if _, err := uuid.Parse(p.RunUUID); err != nil {
			return events.Permanent(fmt.Errorf("sip: bad run id: %w", err))
		}
		var (
			row sipdb.GetNoticeDataRow
			ok  bool
		)
		err = h.pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			var err error
			row, err = sipdb.New(tx).GetNoticeData(ctx, p.RunUUID)
			ok = err == nil
			if err == pgx.ErrNoRows {
				return nil
			}
			return err
		})
		if err != nil {
			return fmt.Errorf("sip: load notice data: %w", err)
		}
		if !ok {
			return events.Permanent(fmt.Errorf("sip: run %s not found", p.RunUUID))
		}
		n := Notice{
			Kind: kinds[eventType], SIPUUID: row.SipUuid, RunUUID: row.RunUuid, Metal: row.Metal, AmountPaise: row.AmountPaise,
			ScheduledFor: row.ScheduledFor.UTC().Truncate(time.Second), FailureCount: int(row.FailureCount),
		}
		switch n.Kind {
		case KindSuccess:
			n.QuantityMg, n.RatePaiseG, n.TransactionUUID = row.QuantityMg, row.RatePaiseG, row.TransactionUuid
			n.FailureCount = 0
		case KindFailure:
			if row.FailureReason != nil {
				n.FailureReason = *row.FailureReason
			}
		case KindReminder:
			n.FailureCount = 0
		}
		if err := h.n.Notify(ctx, row.Phone, n); err != nil {
			return fmt.Errorf("sip: notify: %w", err)
		}
		return nil
	}
}

func (h *handler) cancelled(ctx context.Context, ev events.Event) error {
	p, err := decode(ev)
	if err != nil {
		return err
	}
	var row sipdb.GetSIPNoticeDataRow
	err = h.pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		row, err = sipdb.New(tx).GetSIPNoticeData(ctx, p.SIPUUID)
		return err
	})
	if err == pgx.ErrNoRows {
		return events.Permanent(fmt.Errorf("sip: %s not found", p.SIPUUID))
	}
	if err != nil {
		return fmt.Errorf("sip: load notice data: %w", err)
	}
	reason := p.Reason
	if reason == "" {
		reason = row.CancelReason
	}
	return h.n.Notify(ctx, row.Phone, Notice{
		Kind: KindCancelled, SIPUUID: row.SipUuid, Metal: row.Metal, AmountPaise: row.AmountPaise,
		FailureCount: int(row.FailureCount), CancelReason: reason,
	})
}
