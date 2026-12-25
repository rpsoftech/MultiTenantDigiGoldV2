// Package notifydelivery sends customer messages (receipts, purchase and SIP notices) from event consumers.
//
// A request that wants a message sent saves one event in the same transaction as its change (Notifier.Enqueue) and
// publishes it after the commit. The consumer reads the customer's contact details, writes one notifications row per
// channel, calls the provider outside any transaction, and records the provider's message id. Delivery status comes
// back later through a provider callback (Ingestor). See docs/notifications.md.
//
// The event carries ids and display values (amounts, quantities), never a phone number, an address, a one time
// code or any other secret.
package notifydelivery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify/sendlimit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notifydelivery/notifydeliverydb"
)

// EventType is the single event type of this package. The payload says which message to send.
const EventType = "notification.send"

// Payload is the whole event payload.
type Payload struct {
	Kind string `json:"kind"`
	// Reference is the public uuid of the transaction, for transaction backed kinds (see notify.TransactionBacked).
	Reference string `json:"reference,omitempty"`
	// CustomerUUID and Params are for the other kinds: who to tell and the display values.
	CustomerUUID string            `json:"customer_uuid,omitempty"`
	Params       map[string]string `json:"params,omitempty"`
}

// Request is what a service asks for.
type Request struct {
	Kind string
	// Reference is the public uuid of the transaction, required for transaction backed kinds. The consumer reads
	// the customer, amounts and balance from it.
	Reference string
	// CustomerUUID and Params are for the other kinds. Params fill the template; the shop name is added by the
	// consumer, so leave "shop" out. Params are display values only, never secrets.
	CustomerUUID string
	Params       map[string]string
}

// Notifier is the request side: it saves the event and publishes it after the commit.
type Notifier struct {
	Bus *events.Bus
}

// Enqueue checks the request and saves the notification event in the caller's transaction.
func (n *Notifier) Enqueue(ctx context.Context, tx pgx.Tx, tenantID int64, r Request) (events.Ref, error) {
	if !notify.KnownKind(r.Kind) {
		return events.Ref{}, fmt.Errorf("notifydelivery: no template for kind %q", r.Kind)
	}
	if notify.TransactionBacked(r.Kind) {
		if _, err := uuid.Parse(r.Reference); err != nil {
			return events.Ref{}, fmt.Errorf("notifydelivery: %s needs a transaction uuid: %w", r.Kind, err)
		}
		return events.Save(ctx, tx, tenantID, EventType, Payload{Kind: r.Kind, Reference: r.Reference})
	}
	if _, err := uuid.Parse(r.CustomerUUID); err != nil {
		return events.Ref{}, fmt.Errorf("notifydelivery: %s needs a customer uuid: %w", r.Kind, err)
	}
	return events.Save(ctx, tx, tenantID, EventType, Payload{Kind: r.Kind, CustomerUUID: r.CustomerUUID, Params: r.Params})
}

// Publish queues the saved events after the transaction committed. A failure is logged by the bus and the recovery
// job picks the event up.
func (n *Notifier) Publish(ctx context.Context, refs ...events.Ref) {
	if n == nil || n.Bus == nil {
		return
	}
	_ = n.Bus.Publish(context.WithoutCancel(ctx), refs...)
}

// Handler is the consumer side.
type Handler struct {
	DB *db.Pool
	// Providers are the providers in use. For a channel the first one is the primary and the rest are fallbacks, tried
	// in order when a provider answers notify.ErrProviderUnavailable. A channel without a provider is not used.
	// The row keeps the name of the provider that really carried the message.
	Providers []notify.Provider
	Log       *slog.Logger
	// Limits caps what each tenant sends. Nil means no cap.
	Limits *sendlimit.Limiter
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
}

// Register adds the handler to the consumer.
func Register(c *events.Consumer, h *Handler) {
	c.Handle(EventType, events.Handler{Run: h.run, Failed: h.failed, Policy: events.Policy{TenantVisible: true}})
}

func (h *Handler) now() time.Time {
	if h.Now != nil {
		return h.Now().UTC()
	}
	return time.Now().UTC()
}

type job struct {
	rowUUID   string
	providers []notify.Provider // primary first
	channel   notify.Channel
	to        notify.Recipient
	shop      string
}

func payloadOf(ev events.Event) (Payload, error) {
	var p Payload
	if err := json.Unmarshal(ev.Payload, &p); err != nil {
		return p, events.Permanent(fmt.Errorf("notifydelivery: bad payload: %w", err))
	}
	if !notify.KnownKind(p.Kind) {
		return p, events.Permanent(fmt.Errorf("notifydelivery: no template for kind %q", p.Kind))
	}
	id := p.CustomerUUID
	if notify.TransactionBacked(p.Kind) {
		id = p.Reference
	}
	if _, err := uuid.Parse(id); err != nil {
		return p, events.Permanent(fmt.Errorf("notifydelivery: bad uuid in %s event: %w", p.Kind, err))
	}
	return p, nil
}

// run writes the rows, sends what is still queued and records the outcome. A second delivery of the same event
// finds the rows already sent and sends nothing. After a crash between a send and its record the message goes out
// once more (at least once), with the same message id for providers that deduplicate on it.
func (h *Handler) run(ctx context.Context, ev events.Event) error {
	p, err := payloadOf(ev)
	if err != nil {
		return err
	}
	jobs, content, receipt, err := h.prepare(ctx, ev, p)
	if err != nil {
		return err
	}

	var retry error
	for _, j := range jobs {
		msg := notify.Message{ID: j.rowUUID, Kind: p.Kind, To: j.to, Content: content[j.channel], Receipt: receipt, FromName: j.shop}
		send, err := h.allow(ctx, ev, p.Kind, j)
		if err != nil {
			return err
		}
		if !send {
			continue
		}
		used, id, sendErr := notify.SendWithFailover(ctx, j.providers, msg)
		if used != nil && used.Name() != j.providers[0].Name() {
			h.Log.WarnContext(ctx, "notification sent through a fallback provider", "event", ev.UUID, "channel", string(j.channel),
				"primary", j.providers[0].Name(), "provider", used.Name())
		}
		switch {
		case sendErr == nil:
			// A provider that returns no id is stored as NULL: the unique index on (provider, id) ignores NULL.
			var msgID *string
			if id != "" {
				msgID = &id
			}
			if err := h.record(ctx, ev.TenantID, func(q *notifydeliverydb.Queries) error {
				_, err := q.MarkNotificationSent(ctx, notifydeliverydb.MarkNotificationSentParams{
					TenantID: ev.TenantID, Uuid: j.rowUUID, Provider: used.Name(), ProviderMessageID: msgID, Now: h.now()})
				return err
			}); err != nil {
				return fmt.Errorf("notifydelivery: record sent: %w", err)
			}
		case errors.Is(sendErr, notify.ErrPermanent):
			h.Log.WarnContext(ctx, "notification cannot be delivered", "event", ev.UUID, "channel", string(j.channel),
				"provider", used.Name(), "error", short(sendErr))
			if err := h.record(ctx, ev.TenantID, func(q *notifydeliverydb.Queries) error {
				return q.MarkNotificationFailed(ctx, notifydeliverydb.MarkNotificationFailedParams{
					TenantID: ev.TenantID, Uuid: j.rowUUID, Provider: used.Name(), LastError: short(sendErr), Now: h.now()})
			}); err != nil {
				return fmt.Errorf("notifydelivery: record failure: %w", err)
			}
		default:
			if err := h.record(ctx, ev.TenantID, func(q *notifydeliverydb.Queries) error {
				return q.RecordNotificationAttempt(ctx, notifydeliverydb.RecordNotificationAttemptParams{
					TenantID: ev.TenantID, Uuid: j.rowUUID, Provider: used.Name(), LastError: short(sendErr), Now: h.now()})
			}); err != nil {
				return fmt.Errorf("notifydelivery: record attempt: %w", err)
			}
			retry = fmt.Errorf("notifydelivery: %s via %s: %w", j.channel, used.Name(), sendErr)
		}
	}
	return retry
}

// allow counts the message against the tenant's limit. A message over it is failed on its row, where the tenant's
// data shows it, and is not tried again. The first one in an hour also writes an audit row and an ALERT line.
func (h *Handler) allow(ctx context.Context, ev events.Event, kind string, j job) (bool, error) {
	d, err := h.Limits.Take(ctx, ev.TenantID, kind, j.channel, ev.UUID)
	if err != nil {
		h.Log.WarnContext(ctx, "send limit not checked, the message is sent", "event", ev.UUID, "error", err)
	}
	if d.Alert {
		h.Log.ErrorContext(ctx, "ALERT notification send limit reached", "tenant", ev.TenantID, "kind", kind,
			"channel", string(j.channel), "limit", d.Max, "sent_anyway", d.Send)
	}
	if d.Send && !d.Alert {
		return true, nil
	}
	err = h.record(ctx, ev.TenantID, func(q *notifydeliverydb.Queries) error {
		if d.Alert {
			detail, _ := json.Marshal(map[string]any{"event": ev.UUID, "kind": kind, "channel": string(j.channel),
				"limit": d.Max, "sent_anyway": d.Send})
			entity := "event"
			if err := q.InsertNotificationAudit(ctx, notifydeliverydb.InsertNotificationAuditParams{
				TenantID: &ev.TenantID, Action: "notification_limit_reached", Entity: &entity, Detail: detail}); err != nil {
				return err
			}
		}
		if d.Send {
			return nil
		}
		return q.MarkNotificationFailed(ctx, notifydeliverydb.MarkNotificationFailedParams{TenantID: ev.TenantID,
			Uuid: j.rowUUID, Provider: j.providers[0].Name(), LastError: sendlimit.ErrLimited.Error(), Now: h.now()})
	})
	if err != nil {
		if d.Alert {
			if rerr := h.Limits.Rearm(context.WithoutCancel(ctx), ev.TenantID, kind, j.channel); rerr != nil {
				h.Log.WarnContext(ctx, "send limit alert not recorded", "event", ev.UUID, "error", rerr)
			}
		}
		return false, fmt.Errorf("notifydelivery: record limit: %w", err)
	}
	return d.Send, nil
}

// prepare reads the customer, writes one row per channel and returns the sends still to do, with the rendered
// text of each channel. It runs in one transaction and calls no provider.
func (h *Handler) prepare(ctx context.Context, ev events.Event, p Payload) ([]job, map[notify.Channel]notify.Content, *notify.Receipt, error) {
	var (
		jobs    []job
		content = map[notify.Channel]notify.Content{}
		receipt *notify.Receipt
	)
	err := h.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := notifydeliverydb.New(tx)
		customerUUID := p.CustomerUUID
		var notice *notifydeliverydb.GetTransactionForNoticeRow
		if notify.TransactionBacked(p.Kind) {
			n, err := q.GetTransactionForNotice(ctx, notifydeliverydb.GetTransactionForNoticeParams{TenantID: ev.TenantID, Uuid: p.Reference})
			if errors.Is(err, pgx.ErrNoRows) {
				return events.Permanent(fmt.Errorf("notifydelivery: transaction %s not found", p.Reference))
			}
			if err != nil {
				return err
			}
			notice, customerUUID = &n, n.CustomerUuid
		}
		c, err := q.GetCustomerContact(ctx, notifydeliverydb.GetCustomerContactParams{TenantID: ev.TenantID, Uuid: customerUUID})
		if errors.Is(err, pgx.ErrNoRows) {
			return events.Permanent(fmt.Errorf("notifydelivery: customer %s not found", customerUUID))
		}
		if err != nil {
			return err
		}
		params := map[string]string{"shop": c.Shop}
		if notice != nil {
			r := receiptOf(*notice)
			params = notify.ReceiptParams(r, c.Shop)
			if p.Kind == notify.KindReceiptCounterCredit || p.Kind == notify.KindReceiptWithdrawal {
				receipt = &r
			}
		}
		for k, v := range p.Params {
			params[k] = v
		}
		rendered, err := notify.Render(p.Kind, params)
		if err != nil {
			return events.Permanent(err)
		}
		byChannel := map[notify.Channel][]notify.Provider{}
		var order []notify.Channel
		for _, prov := range h.Providers {
			if _, seen := byChannel[prov.Channel()]; !seen {
				order = append(order, prov.Channel())
			}
			byChannel[prov.Channel()] = append(byChannel[prov.Channel()], prov)
		}
		for _, ch := range order {
			provs := byChannel[ch]
			prov := provs[0]
			to, masked, ok := recipientFor(ch, c)
			if !ok {
				continue
			}
			row, err := q.UpsertNotification(ctx, notifydeliverydb.UpsertNotificationParams{
				TenantID: ev.TenantID, CustomerID: c.ID, EventUuid: ev.UUID, Kind: p.Kind,
				Channel: string(prov.Channel()), Provider: prov.Name(), RecipientMasked: masked})
			if err != nil {
				return err
			}
			if row.Status != "queued" {
				continue // sent by an earlier try of this event
			}
			content[ch] = rendered
			jobs = append(jobs, job{rowUUID: row.Uuid, providers: provs, channel: ch, to: to, shop: c.Shop})
		}
		return nil
	})
	return jobs, content, receipt, err
}

// receiptOf rebuilds the receipt of a transaction. Signs follow the ledger: a withdrawal has a negative quantity.
func receiptOf(n notifydeliverydb.GetTransactionForNoticeRow) notify.Receipt {
	r := notify.Receipt{
		Kind: "counter_credit", Reference: n.Uuid, Metal: n.Metal, QuantityMg: n.QuantityMg, RatePaiseG: n.RatePaiseG,
		ValuePaise: n.AmountPaise + n.DiscountPaise, DiscountPaise: n.DiscountPaise, PaidPaise: n.AmountPaise, BalanceMg: n.BalanceMg,
	}
	if n.CompletedAt != nil {
		r.IssuedAt = *n.CompletedAt
	}
	if n.Type == "withdrawal" {
		r.Kind, r.ValuePaise, r.DiscountPaise = "withdrawal", -n.AmountPaise, 0
	}
	return r
}

func recipientFor(ch notify.Channel, c notifydeliverydb.GetCustomerContactRow) (notify.Recipient, string, bool) {
	switch ch {
	case notify.ChannelWhatsApp:
		n := c.Phone
		if c.Whatsapp != nil && strings.TrimSpace(*c.Whatsapp) != "" {
			n = strings.TrimSpace(*c.Whatsapp)
		}
		if n == "" {
			return notify.Recipient{}, "", false
		}
		return notify.Recipient{Phone: n}, notify.MaskPhone(n), true
	case notify.ChannelEmail:
		if c.Email == nil || strings.TrimSpace(*c.Email) == "" {
			return notify.Recipient{}, "", false
		}
		e := strings.TrimSpace(*c.Email)
		return notify.Recipient{Email: e}, notify.MaskEmail(e), true
	}
	return notify.Recipient{}, "", false
}

// record runs one write in its own tenant transaction, after the provider call.
func (h *Handler) record(ctx context.Context, tenantID int64, fn func(q *notifydeliverydb.Queries) error) error {
	ctx = db.WithTenantID(context.WithoutCancel(ctx), tenantID)
	return h.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error { return fn(notifydeliverydb.New(tx)) })
}

// failed runs after the last try. Rows that never left the queue are failed and an audit row says so. The money
// movement the message was about is untouched: a missing message never undoes it.
func (h *Handler) failed(ctx context.Context, ev events.Event, cause error) error {
	return h.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := notifydeliverydb.New(tx)
		n, err := q.FailOpenNotifications(ctx, notifydeliverydb.FailOpenNotificationsParams{
			TenantID: ev.TenantID, EventUuid: ev.UUID, Now: h.now()})
		if err != nil {
			return err
		}
		detail, _ := json.Marshal(map[string]any{"event": ev.UUID, "failed_rows": n, "error": short(cause)})
		entity := "event"
		return q.InsertNotificationAudit(ctx, notifydeliverydb.InsertNotificationAuditParams{
			TenantID: &ev.TenantID, Action: "notification_send_failed", Entity: &entity, Detail: detail})
	})
}

// short keeps an error text small enough for a row and free of anything but the first line.
func short(err error) string {
	if err == nil {
		return ""
	}
	s, _, _ := strings.Cut(err.Error(), "\n")
	if len(s) > 200 {
		s = s[:200]
	}
	return strings.ToValidUTF8(s, "")
}
