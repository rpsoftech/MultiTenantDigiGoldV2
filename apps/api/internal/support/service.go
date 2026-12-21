// Package support is the support ticket service on two levels: a customer writes to the tenant, and a tenant writes to
// the platform. See docs/support.md.
//
// Who sees what:
//
//   - A customer sees their own tickets to the tenant, and nothing else.
//   - Tenant staff (owner, counter staff) see and answer the customer tickets of their tenant. Any staff member can write
//     to the platform and sees the tickets they wrote; the owner sees all of the tenant's tickets to the platform.
//   - Platform support sees the tickets raised to the platform, of every tenant, and nothing else. A customer ticket is
//     invisible to it at the database level (see db/migrations/0020_support_tickets.sql). A tenant that wants platform
//     help with a customer ticket escalates it: that makes a new tenant to platform ticket holding only the subject, the
//     note and the messages the tenant chose to copy.
//
// Every status change goes through the small state machine in state.go and is written to support_ticket_transitions and
// to the audit trail. Replies are append-only. Message text never reaches a log, an audit row, an event or a
// notification: a customer is told only that something happened, with the subject line cut short.
package support

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notifydelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/support/supportdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Who a ticket is raised to.
const (
	ToTenant   = "tenant"
	ToPlatform = "platform"
)

// Kinds of actor.
const (
	ActorCustomer        = "customer"
	ActorTenantStaff     = "tenant_staff"
	ActorPlatformSupport = "platform_support"
)

// Staff roles the service knows (they match auth.Role*; the service does not import the constants to stay small).
const (
	roleOwner        = "owner"
	roleCounterStaff = "counter_staff"
)

// Platform roles that may work tickets (staff_users.platform_role).
const (
	PlatformSupport = "support"
	PlatformGod     = "god"
)

// Limits. The sizes are in characters, not bytes.
const (
	MaxSubject = 120
	MaxBody    = 4000
	// MaxCopied is how many customer messages an escalation may copy.
	MaxCopied = 10
	// TicketsPerHour and MessagesPerWindow cap one person's writing. A reply by a person counts once, wherever it is.
	TicketsPerHour    = 5
	MessagesPerWindow = 20
	MessageWindow     = 10 * time.Minute
	TicketWindow      = time.Hour
	// notifySubject is how much of a subject a customer's message may carry.
	notifySubject = 60

	defaultPage = 20
	maxPage     = 50
)

// Errors returned by the service.
var (
	ErrNotFound         = errors.New("support: not found")
	ErrForbidden        = errors.New("support: not allowed")
	ErrBadRequest       = errors.New("support: invalid request")
	ErrKeyConflict      = errors.New("support: idempotency key was used for a different request")
	ErrAlreadyEscalated = errors.New("support: this ticket was already escalated")
)

// RateLimitedError says a limit was hit and how long to wait.
type RateLimitedError struct{ RetryAfter time.Duration }

func (e *RateLimitedError) Error() string { return "support: rate limited" }

// Notices queues customer messages in the caller's transaction and publishes them after the commit.
// *notifydelivery.Notifier implements it.
type Notices interface {
	Enqueue(ctx context.Context, tx pgx.Tx, tenantID int64, r notifydelivery.Request) (events.Ref, error)
	Publish(ctx context.Context, refs ...events.Ref)
}

// Actor is who calls the service. Build it from the signed in principal, never from the request body.
type Actor struct {
	Type string // ActorCustomer, ActorTenantStaff or ActorPlatformSupport
	// UUID is the public uuid of the customer, staff user or platform user.
	UUID string
	// Role is the staff role (tenant staff) or the platform role (platform support).
	Role string
	// CustomerID and StaffID are the internal ids of a tenant customer or tenant staff member. They never leave the server.
	CustomerID int64
	StaffID    int64
	// IP is the caller's address, for the audit trail.
	IP string
}

// Service is the ticket service. Tenant calls need the tenant in the context (db.WithTenantID).
type Service struct {
	DB      *db.Pool
	Notices Notices
	Log     *slog.Logger
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
}

// New checks the collaborators and returns a service.
func New(pool *db.Pool, notices Notices, log *slog.Logger) (*Service, error) {
	if pool == nil || notices == nil || log == nil {
		return nil, errors.New("support: pool, notices and logger are required")
	}
	return &Service{DB: pool, Notices: notices, Log: log}, nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// ---------------------------------------------------------------- views

// Message is one reply as the API shows it.
type Message struct {
	UUID       string
	AuthorType string
	// AuthorUUID is empty when the viewer may not know who wrote it (a customer looking at a staff reply).
	AuthorUUID string
	Mine       bool
	Body       string
	// Copied is true for a message a tenant copied into an escalation.
	Copied    bool
	CreatedAt time.Time
}

// Transition is one status change as the API shows it.
type Transition struct {
	From      string
	To        string
	Cause     string
	ActorType string
	CreatedAt time.Time
}

// Ticket is a ticket as the API shows it.
type Ticket struct {
	UUID     string
	RaisedTo string
	Subject  string
	Status   string
	// TenantUUID is set for platform support only.
	TenantUUID string
	// CustomerUUID is set for tenant staff on a customer ticket, RaisedByUUID for tenant staff and platform support on
	// a ticket to the platform.
	CustomerUUID string
	RaisedByUUID string
	// EscalatedFrom is the customer ticket a tenant ticket to the platform came from. Tenant staff only: the platform
	// never learns it. Escalated is true for everybody who may see the ticket.
	Escalated     bool
	EscalatedFrom string
	// EscalatedTo is the platform ticket a customer ticket was escalated into. Tenant staff only.
	EscalatedTo    string
	CreatedAt      time.Time
	UpdatedAt      time.Time
	LastActivityAt time.Time
	ResolvedAt     *time.Time
	ClosedAt       *time.Time
	ReopenCount    int
	// Messages and History are filled by Get and the calls that return the whole ticket.
	Messages []Message
	History  []Transition
	// Replayed is true when an earlier call with the same idempotency key already did this.
	Replayed bool

	id       int64
	tenantID int64
}

// ---------------------------------------------------------------- inputs

// CreateInput opens a ticket. A customer opens one to the tenant, tenant staff open one to the platform.
type CreateInput struct {
	Subject string
	Body    string
	Key     string
}

// ReplyInput adds a message.
type ReplyInput struct {
	Body string
	Key  string
}

// EscalateInput makes a platform ticket out of a customer ticket. The new ticket holds what is written here and the
// messages named in CopyMessages, and nothing else of the customer ticket.
type EscalateInput struct {
	Subject string
	Body    string
	// CopyMessages are public uuids of messages of the customer ticket to copy as they are.
	CopyMessages []string
	Key          string
}

// ListFilter narrows a list.
type ListFilter struct {
	// Status is empty for all.
	Status string
	// Scope is for tenant staff: ToTenant (the customers' tickets) or ToPlatform (the tenant's own tickets to the
	// platform). Empty picks ToTenant when the role may handle customer tickets, else ToPlatform.
	Scope string
	// TenantUUID narrows platform support's list to one tenant.
	TenantUUID string
	// After is the uuid of the last ticket of the previous page.
	After string
	Limit int
}

func scrub(s string) string {
	// A message keeps its line breaks and tabs; any other control character is dropped.
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return r
		}
		if r == '\r' {
			return -1
		}
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return -1
		}
		return r
	}, s)
}

func cleanSubject(s string) (string, error) {
	s = strings.Join(strings.Fields(scrub(s)), " ")
	if n := utf8.RuneCountInString(s); n < 1 || n > MaxSubject {
		return "", fmt.Errorf("%w: subject must be 1 to %d characters", ErrBadRequest, MaxSubject)
	}
	return s, nil
}

func cleanBody(s string) (string, error) {
	s = strings.TrimSpace(scrub(strings.ReplaceAll(s, "\r\n", "\n")))
	if n := utf8.RuneCountInString(s); n < 1 || n > MaxBody {
		return "", fmt.Errorf("%w: body must be 1 to %d characters", ErrBadRequest, MaxBody)
	}
	return s, nil
}

func checkKey(k string) error {
	if k == "" || len(k) > txhttp.MaxKeyLen {
		return fmt.Errorf("%w: idempotency key", ErrBadRequest)
	}
	return nil
}

// scoped makes the stored key. It starts with the caller's uuid, so two people never meet on one key.
func (a Actor) scoped(key string) string { return a.UUID + ":" + key }

func (a Actor) valid() bool {
	switch a.Type {
	case ActorCustomer:
		return a.UUID != "" && a.CustomerID > 0
	case ActorTenantStaff:
		return a.UUID != "" && a.StaffID > 0
	case ActorPlatformSupport:
		return a.UUID != "" && (a.Role == PlatformSupport || a.Role == PlatformGod)
	}
	return false
}

func (a Actor) handlesCustomerTickets() bool {
	return a.Type == ActorTenantStaff && (a.Role == roleOwner || a.Role == roleCounterStaff)
}

func cleanIP(ip string) string {
	if a, err := netip.ParseAddr(strings.TrimSpace(ip)); err == nil {
		return a.WithZone("").String()
	}
	return ""
}

// ---------------------------------------------------------------- transactions

// run runs fn in a transaction of the caller: a tenant transaction for a customer or tenant staff, and a platform
// support transaction (the platform policies of the support tables) for platform support. It also tells the change log
// who acts.
func (s *Service) run(ctx context.Context, a Actor, fn func(ctx context.Context, tx pgx.Tx, q *supportdb.Queries, tenantID int64) error) error {
	if !a.valid() {
		return ErrForbidden
	}
	kind := db.ActorStaff
	if a.Type == ActorCustomer {
		kind = db.ActorCustomer
	}
	ctx = db.WithActor(ctx, db.Actor{Kind: kind, Ref: a.UUID})
	if a.Type == ActorPlatformSupport {
		return s.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			q := supportdb.New(tx)
			if err := q.EnablePlatform(ctx); err != nil {
				return fmt.Errorf("support: platform session: %w", err)
			}
			return fn(ctx, tx, q, 0)
		})
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	return s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return fn(ctx, tx, supportdb.New(tx), tenantID)
	})
}

// sideOf says what the actor may do with the ticket, or that it does not exist for them.
func (a Actor) sideOf(t supportdb.SupportTicket) (Side, error) {
	switch a.Type {
	case ActorCustomer:
		if t.RaisedTo == ToTenant && t.CustomerID != nil && *t.CustomerID == a.CustomerID {
			return Requester, nil
		}
	case ActorTenantStaff:
		if t.RaisedTo == ToTenant {
			if a.handlesCustomerTickets() {
				return Responder, nil
			}
			return "", ErrNotFound
		}
		if a.Role == roleOwner || (t.RaisedByStaffID != nil && *t.RaisedByStaffID == a.StaffID) {
			return Requester, nil
		}
	case ActorPlatformSupport:
		if t.RaisedTo == ToPlatform {
			return Responder, nil
		}
	}
	return "", ErrNotFound
}

func (a Actor) transitionActor() (typ string, customer, staff *int64) {
	switch a.Type {
	case ActorCustomer:
		return ActorCustomer, &a.CustomerID, nil
	case ActorTenantStaff:
		return ActorTenantStaff, nil, &a.StaffID
	}
	return ActorPlatformSupport, nil, nil
}

// audit writes an audit row in the ticket's tenant. A platform support action is written as actor_type 'platform'.
func (s *Service) audit(ctx context.Context, tx pgx.Tx, a Actor, tenantID int64, now time.Time, action string, ticketID int64, detail map[string]any) error {
	e := audit.Entry{Action: action, Entity: "support_ticket", EntityID: ticketID, IP: cleanIP(a.IP), Detail: detail}
	switch a.Type {
	case ActorCustomer:
		e.ActorType, e.ActorID = "customer", a.CustomerID
	case ActorTenantStaff:
		e.ActorType, e.ActorID = "staff", a.StaffID
	default:
		e.ActorType = "platform"
		if e.Detail == nil {
			e.Detail = map[string]any{}
		}
		e.Detail["platform_user"] = a.UUID
		e.Detail["platform_role"] = a.Role
	}
	return audit.Append(ctx, tx, tenantID, now, e)
}

// ---------------------------------------------------------------- conversion

func ptrInt(p *int64) int64 {
	if p == nil {
		return 0
	}
	return *p
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// view builds the ticket as seen by a. Fields a may not know stay empty.
func view(a Actor, t supportdb.SupportTicket) Ticket {
	out := Ticket{
		UUID: t.Uuid, RaisedTo: t.RaisedTo, Subject: t.Subject, Status: t.Status, Escalated: t.EscalatedFromID != nil,
		CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, LastActivityAt: t.LastActivityAt, ResolvedAt: t.ResolvedAt,
		ClosedAt: t.ClosedAt, ReopenCount: int(t.ReopenCount), id: t.ID, tenantID: t.TenantID,
	}
	switch a.Type {
	case ActorTenantStaff:
		out.CustomerUUID = deref(t.CustomerUuid)
		out.RaisedByUUID = deref(t.RaisedByStaffUuid)
		out.EscalatedFrom = deref(t.EscalatedFromUuid)
	case ActorPlatformSupport:
		out.TenantUUID = t.TenantUuid
		out.RaisedByUUID = deref(t.RaisedByStaffUuid)
	}
	return out
}

func viewMessage(a Actor, m supportdb.SupportTicketMessage) Message {
	out := Message{UUID: m.Uuid, AuthorType: m.AuthorType, Body: m.Body, Copied: m.Copied, CreatedAt: m.CreatedAt, Mine: m.AuthorUuid == a.UUID}
	// A customer is told who wrote it only by the author type; staff and platform users are not named to them.
	if a.Type != ActorCustomer || out.Mine {
		out.AuthorUUID = m.AuthorUuid
	}
	return out
}

func viewTransition(t supportdb.SupportTicketTransition) Transition {
	return Transition{From: deref(t.FromStatus), To: t.ToStatus, Cause: t.Cause, ActorType: t.ActorType, CreatedAt: t.CreatedAt}
}

// full loads the messages and the history of a ticket.
func full(ctx context.Context, q *supportdb.Queries, a Actor, t supportdb.SupportTicket) (Ticket, error) {
	out := view(a, t)
	msgs, err := q.ListMessages(ctx, t.ID)
	if err != nil {
		return Ticket{}, fmt.Errorf("support: messages: %w", err)
	}
	for _, m := range msgs {
		out.Messages = append(out.Messages, viewMessage(a, m))
	}
	tr, err := q.ListTransitions(ctx, t.ID)
	if err != nil {
		return Ticket{}, fmt.Errorf("support: history: %w", err)
	}
	for _, x := range tr {
		out.History = append(out.History, viewTransition(x))
	}
	if a.Type == ActorTenantStaff && t.RaisedTo == ToTenant {
		esc, err := q.GetEscalationOf(ctx, supportdb.GetEscalationOfParams{SourceID: t.ID, TenantID: t.TenantID})
		if err == nil {
			out.EscalatedTo = esc.Uuid
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return Ticket{}, fmt.Errorf("support: escalation: %w", err)
		}
	}
	return out, nil
}

// ---------------------------------------------------------------- limits

func (s *Service) limitTickets(ctx context.Context, q *supportdb.Queries, a Actor, now time.Time) error {
	r, err := q.CountRecentTickets(ctx, supportdb.CountRecentTicketsParams{PersonUuid: a.UUID, Since: now.Add(-TicketWindow)})
	if err != nil {
		return fmt.Errorf("support: ticket limit: %w", err)
	}
	if r.Opened >= TicketsPerHour {
		return &RateLimitedError{RetryAfter: r.Oldest.Add(TicketWindow).Sub(now)}
	}
	return nil
}

func (s *Service) limitMessages(ctx context.Context, q *supportdb.Queries, a Actor, now time.Time, adding int64) error {
	r, err := q.CountRecentMessages(ctx, supportdb.CountRecentMessagesParams{PersonUuid: a.UUID, Since: now.Add(-MessageWindow)})
	if err != nil {
		return fmt.Errorf("support: message limit: %w", err)
	}
	if r.Written+adding > MessagesPerWindow {
		return &RateLimitedError{RetryAfter: r.Oldest.Add(MessageWindow).Sub(now)}
	}
	return nil
}

// ---------------------------------------------------------------- create

// Create opens a ticket. A customer's goes to the tenant, tenant staff's to the platform. Calling it again with the
// same idempotency key, subject and text returns the first ticket and writes nothing.
func (s *Service) Create(ctx context.Context, a Actor, in CreateInput) (Ticket, error) {
	if !a.valid() || a.Type == ActorPlatformSupport {
		return Ticket{}, ErrForbidden
	}
	subject, err := cleanSubject(in.Subject)
	if err != nil {
		return Ticket{}, err
	}
	body, err := cleanBody(in.Body)
	if err != nil {
		return Ticket{}, err
	}
	if err := checkKey(in.Key); err != nil {
		return Ticket{}, err
	}
	raisedTo := ToTenant
	if a.Type == ActorTenantStaff {
		raisedTo = ToPlatform
	}
	key := a.scoped(in.Key)
	now := s.now()

	var out Ticket
	err = s.run(ctx, a, func(ctx context.Context, tx pgx.Tx, q *supportdb.Queries, tenantID int64) error {
		replay := func(prev supportdb.SupportTicket) error {
			first, err := q.GetMessageByKey(ctx, supportdb.GetMessageByKeyParams{TicketID: prev.ID, IdempotencyKey: key})
			if err != nil {
				return fmt.Errorf("support: load first message: %w", err)
			}
			if prev.Subject != subject || first.Body != body || prev.RaisedTo != raisedTo {
				return ErrKeyConflict
			}
			out, err = full(ctx, q, a, prev)
			out.Replayed = true
			return err
		}
		byKey := func() (supportdb.SupportTicket, error) {
			return q.GetTicketByKey(ctx, supportdb.GetTicketByKeyParams{TenantID: tenantID, IdempotencyKey: key})
		}
		if prev, err := byKey(); err == nil {
			return replay(prev)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("support: load by key: %w", err)
		}
		if err := s.limitTickets(ctx, q, a, now); err != nil {
			return err
		}
		if err := s.limitMessages(ctx, q, a, now, 1); err != nil {
			return err
		}
		p := supportdb.InsertTicketParams{TenantID: tenantID, RaisedTo: raisedTo, Subject: subject, IdempotencyKey: key, Now: now}
		if a.Type == ActorCustomer {
			p.CustomerID, p.CustomerUuid = &a.CustomerID, &a.UUID
		} else {
			p.RaisedByStaffID, p.RaisedByStaffUuid = &a.StaffID, &a.UUID
		}
		t, err := q.InsertTicket(ctx, p)
		if errors.Is(err, pgx.ErrNoRows) { // a concurrent call with the same key committed first
			prev, err := byKey()
			if err != nil {
				return fmt.Errorf("support: load by key: %w", err)
			}
			return replay(prev)
		}
		if err != nil {
			return fmt.Errorf("support: insert ticket: %w", err)
		}
		if err := s.appendMessage(ctx, q, a, t, body, false, key, now); err != nil {
			return err
		}
		if err := s.recordTransition(ctx, q, a, t, nil, StatusOpen, "created", now); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, a, tenantID, now, "support_ticket_created", t.ID, map[string]any{"raised_to": raisedTo}); err != nil {
			return err
		}
		out, err = full(ctx, q, a, t)
		return err
	})
	return out, err
}

func (s *Service) appendMessage(ctx context.Context, q *supportdb.Queries, a Actor, t supportdb.SupportTicket, body string, copied bool, key string, now time.Time) error {
	p := supportdb.InsertMessageParams{TenantID: t.TenantID, TicketID: t.ID, RaisedTo: t.RaisedTo, AuthorUuid: a.UUID, Body: body,
		Copied: copied, IdempotencyKey: key, Now: now}
	p.AuthorType, p.AuthorCustomerID, p.AuthorStaffID = a.authorColumns()
	if _, err := q.InsertMessage(ctx, p); err != nil {
		return fmt.Errorf("support: insert message: %w", err)
	}
	return nil
}

func (a Actor) authorColumns() (typ string, customer, staff *int64) {
	return a.transitionActor()
}

func (s *Service) recordTransition(ctx context.Context, q *supportdb.Queries, a Actor, t supportdb.SupportTicket, from *string, to, cause string, now time.Time) error {
	typ, cust, staff := a.transitionActor()
	if err := q.InsertTransition(ctx, supportdb.InsertTransitionParams{TenantID: t.TenantID, TicketID: t.ID, RaisedTo: t.RaisedTo,
		FromStatus: from, ToStatus: to, Cause: cause, ActorType: typ, ActorCustomerID: cust, ActorStaffID: staff, ActorUuid: a.UUID, Now: now}); err != nil {
		return fmt.Errorf("support: record transition: %w", err)
	}
	return nil
}

// ---------------------------------------------------------------- read

// load finds a ticket for the actor: a tenant ticket by tenant, a platform ticket by the platform policy.
func load(ctx context.Context, q *supportdb.Queries, a Actor, tenantID int64, ticketUUID string, lock bool) (supportdb.SupportTicket, error) {
	var (
		t   supportdb.SupportTicket
		err error
	)
	switch {
	case a.Type == ActorPlatformSupport && lock:
		t, err = q.GetPlatformTicketForUpdate(ctx, ticketUUID)
	case a.Type == ActorPlatformSupport:
		t, err = q.GetPlatformTicket(ctx, ticketUUID)
	case lock:
		t, err = q.GetTicketForUpdate(ctx, supportdb.GetTicketForUpdateParams{Uuid: ticketUUID, TenantID: tenantID})
	default:
		t, err = q.GetTicket(ctx, supportdb.GetTicketParams{Uuid: ticketUUID, TenantID: tenantID})
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return t, ErrNotFound
	}
	if err != nil {
		return t, fmt.Errorf("support: load ticket: %w", err)
	}
	return t, nil
}

// Get returns one ticket with its messages and history. Platform support reading a tenant's ticket is audited in the
// tenant's trail, in the same transaction: the answer is never returned without the row.
func (s *Service) Get(ctx context.Context, a Actor, ticketUUID string) (Ticket, error) {
	if !txhttp.ValidUUID(ticketUUID) {
		return Ticket{}, ErrNotFound
	}
	var out Ticket
	err := s.run(ctx, a, func(ctx context.Context, tx pgx.Tx, q *supportdb.Queries, tenantID int64) error {
		t, err := load(ctx, q, a, tenantID, ticketUUID, false)
		if err != nil {
			return err
		}
		if _, err := a.sideOf(t); err != nil {
			return err
		}
		if a.Type == ActorPlatformSupport {
			if err := s.audit(ctx, tx, a, t.TenantID, s.now(), "support_ticket_read", t.ID, nil); err != nil {
				return err
			}
		}
		out, err = full(ctx, q, a, t)
		return err
	})
	return out, err
}

// List returns one page of tickets, newest activity first, and the uuid to pass as After for the next page ("" at the
// end). Platform support reading other tenants' tickets is audited once per tenant in the page.
func (s *Service) List(ctx context.Context, a Actor, f ListFilter) ([]Ticket, string, error) {
	if !a.valid() {
		return nil, "", ErrForbidden
	}
	if f.Status != "" && !ValidStatus(f.Status) {
		return nil, "", fmt.Errorf("%w: status", ErrBadRequest)
	}
	for _, id := range []string{f.After, f.TenantUUID} {
		if id != "" && !txhttp.ValidUUID(id) {
			return nil, "", fmt.Errorf("%w: uuid", ErrBadRequest)
		}
	}
	limit := f.Limit
	if limit <= 0 {
		limit = defaultPage
	}
	limit = min(limit, maxPage)
	status, after := nilIfEmpty(f.Status), nilIfEmpty(f.After)

	var rows []supportdb.SupportTicket
	var tenants []int64
	var hasMore bool
	err := s.run(ctx, a, func(ctx context.Context, tx pgx.Tx, q *supportdb.Queries, tenantID int64) error {
		var err error
		switch a.Type {
		case ActorPlatformSupport:
			rows, err = q.ListPlatformTickets(ctx, supportdb.ListPlatformTicketsParams{
				Status: status, TenantUuid: nilIfEmpty(f.TenantUUID), BeforeUuid: after, MaxRows: int32(limit + 1)})
		case ActorCustomer:
			to := ToTenant
			rows, err = q.ListTickets(ctx, supportdb.ListTicketsParams{TenantID: tenantID, RaisedTo: &to, CustomerID: &a.CustomerID,
				Status: status, BeforeUuid: after, MaxRows: int32(limit + 1)})
		default:
			scope := f.Scope
			if scope == "" {
				scope = ToPlatform
				if a.handlesCustomerTickets() {
					scope = ToTenant
				}
			}
			p := supportdb.ListTicketsParams{TenantID: tenantID, RaisedTo: &scope, Status: status, BeforeUuid: after, MaxRows: int32(limit + 1)}
			switch scope {
			case ToTenant:
				if !a.handlesCustomerTickets() {
					return ErrForbidden
				}
			case ToPlatform:
				if a.Role != roleOwner {
					p.StaffID = &a.StaffID
				}
			default:
				return fmt.Errorf("%w: scope", ErrBadRequest)
			}
			rows, err = q.ListTickets(ctx, p)
		}
		if err != nil {
			return fmt.Errorf("support: list: %w", err)
		}
		hasMore = len(rows) > limit
		if hasMore {
			rows = rows[:limit]
		}
		if a.Type == ActorPlatformSupport {
			seen := map[int64]int{}
			for _, t := range rows {
				if seen[t.TenantID] == 0 {
					tenants = append(tenants, t.TenantID)
				}
				seen[t.TenantID]++
			}
			now := s.now()
			for _, id := range tenants {
				if err := s.audit(ctx, tx, a, id, now, "support_ticket_listed", 0, map[string]any{"count": seen[id]}); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	next := ""
	if hasMore {
		next = rows[len(rows)-1].Uuid
	}
	out := make([]Ticket, 0, len(rows))
	for _, t := range rows {
		out = append(out, view(a, t))
	}
	return out, next, nil
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// ---------------------------------------------------------------- reply

// Reply adds a message to a ticket. It is append-only: a mistake is corrected with another reply. A reply by the
// responder moves an open ticket to pending, a reply by the requester moves a pending or resolved ticket back to open.
// Calling it again with the same idempotency key and text returns the first message and writes nothing.
func (s *Service) Reply(ctx context.Context, a Actor, ticketUUID string, in ReplyInput) (Ticket, error) {
	if !txhttp.ValidUUID(ticketUUID) {
		return Ticket{}, ErrNotFound
	}
	body, err := cleanBody(in.Body)
	if err != nil {
		return Ticket{}, err
	}
	if err := checkKey(in.Key); err != nil {
		return Ticket{}, err
	}
	key := a.scoped(in.Key)
	now := s.now()

	var (
		out  Ticket
		refs []events.Ref
	)
	err = s.run(ctx, a, func(ctx context.Context, tx pgx.Tx, q *supportdb.Queries, tenantID int64) error {
		refs = nil
		t, err := load(ctx, q, a, tenantID, ticketUUID, true)
		if err != nil {
			return err
		}
		side, err := a.sideOf(t)
		if err != nil {
			return err
		}
		if prev, err := q.GetMessageByKey(ctx, supportdb.GetMessageByKeyParams{TicketID: t.ID, IdempotencyKey: key}); err == nil {
			if prev.Body != body {
				return ErrKeyConflict
			}
			out, err = full(ctx, q, a, t)
			out.Replayed = true
			return err
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("support: load by key: %w", err)
		}
		to, changed, err := replyMove(t.Status, side, t.ResolvedAt, now)
		if err != nil {
			return err
		}
		if err := s.limitMessages(ctx, q, a, now, 1); err != nil {
			return err
		}
		if err := s.appendMessage(ctx, q, a, t, body, false, key, now); err != nil {
			return err
		}
		from := t.Status
		if changed {
			moved, err := q.MoveTicket(ctx, supportdb.MoveTicketParams{ID: t.ID, FromStatus: from, ToStatus: to, Now: now})
			if err != nil {
				return fmt.Errorf("support: move ticket: %w", err)
			}
			t = moved
			if err := s.recordTransition(ctx, q, a, t, &from, to, "reply", now); err != nil {
				return err
			}
		} else if err := q.TouchTicket(ctx, supportdb.TouchTicketParams{ID: t.ID, Now: now}); err != nil {
			return fmt.Errorf("support: touch ticket: %w", err)
		}
		detail := map[string]any{"raised_to": t.RaisedTo}
		if changed {
			detail["from"], detail["to"] = from, to
		}
		if err := s.audit(ctx, tx, a, t.TenantID, now, "support_ticket_replied", t.ID, detail); err != nil {
			return err
		}
		// The customer hears about an answer from the shop. Nobody else gets a message today (docs/support.md).
		if t.RaisedTo == ToTenant && side == Responder && t.CustomerUuid != nil {
			r, err := s.Notices.Enqueue(ctx, tx, t.TenantID, notifydelivery.Request{Kind: notify.KindSupportReply, CustomerUUID: *t.CustomerUuid,
				Params: map[string]string{"subject": shortSubject(t.Subject)}})
			if err != nil {
				return fmt.Errorf("support: notice: %w", err)
			}
			refs = append(refs, r)
		}
		fresh, err := load(ctx, q, a, tenantID, ticketUUID, false)
		if err != nil {
			return err
		}
		out, err = full(ctx, q, a, fresh)
		return err
	})
	if err != nil {
		return Ticket{}, err
	}
	s.Notices.Publish(ctx, refs...)
	return out, nil
}

// shortSubject is what a customer's message may carry of the subject: one line, cut short.
func shortSubject(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= notifySubject {
		return s
	}
	r := []rune(s)
	return strings.TrimSpace(string(r[:notifySubject-1])) + "…"
}

// ---------------------------------------------------------------- status

// Move changes the status of a ticket along the rules in state.go. Asking for the status the ticket already has is a
// repeat: it returns the ticket and writes nothing.
func (s *Service) Move(ctx context.Context, a Actor, ticketUUID, to string) (Ticket, error) {
	if !txhttp.ValidUUID(ticketUUID) {
		return Ticket{}, ErrNotFound
	}
	if !ValidStatus(to) {
		return Ticket{}, fmt.Errorf("%w: status", ErrBadRequest)
	}
	now := s.now()
	var (
		out  Ticket
		refs []events.Ref
	)
	err := s.run(ctx, a, func(ctx context.Context, tx pgx.Tx, q *supportdb.Queries, tenantID int64) error {
		refs = nil
		t, err := load(ctx, q, a, tenantID, ticketUUID, true)
		if err != nil {
			return err
		}
		side, err := a.sideOf(t)
		if err != nil {
			return err
		}
		if t.Status == to {
			out, err = full(ctx, q, a, t)
			out.Replayed = true
			return err
		}
		if err := CheckMove(t.Status, to, side, t.ResolvedAt, now); err != nil {
			return err
		}
		from := t.Status
		moved, err := q.MoveTicket(ctx, supportdb.MoveTicketParams{ID: t.ID, FromStatus: from, ToStatus: to, Now: now})
		if err != nil {
			return fmt.Errorf("support: move ticket: %w", err)
		}
		if err := s.recordTransition(ctx, q, a, moved, &from, to, "manual", now); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, a, t.TenantID, now, "support_ticket_status", t.ID, map[string]any{"from": from, "to": to}); err != nil {
			return err
		}
		if t.RaisedTo == ToTenant && side == Responder && t.CustomerUuid != nil && to != StatusPending {
			r, err := s.Notices.Enqueue(ctx, tx, t.TenantID, notifydelivery.Request{Kind: notify.KindSupportStatus, CustomerUUID: *t.CustomerUuid,
				Params: map[string]string{"subject": shortSubject(t.Subject), "status": to}})
			if err != nil {
				return fmt.Errorf("support: notice: %w", err)
			}
			refs = append(refs, r)
		}
		out, err = full(ctx, q, a, moved)
		return err
	})
	if err != nil {
		return Ticket{}, err
	}
	s.Notices.Publish(ctx, refs...)
	return out, nil
}

// ---------------------------------------------------------------- escalation

const escalatedOnce = "support_tickets_escalated_once"

// Escalate makes a ticket to the platform out of a customer ticket. Only the owner and counter staff of the tenant can,
// and only once per ticket. The new ticket has the subject and the note written here, plus the messages named in
// CopyMessages as they were written. It carries no customer identifier and no other message, and the customer ticket
// itself stays invisible to the platform.
func (s *Service) Escalate(ctx context.Context, a Actor, ticketUUID string, in EscalateInput) (Ticket, error) {
	if !a.valid() || !a.handlesCustomerTickets() {
		return Ticket{}, ErrForbidden
	}
	if !txhttp.ValidUUID(ticketUUID) {
		return Ticket{}, ErrNotFound
	}
	subject, err := cleanSubject(in.Subject)
	if err != nil {
		return Ticket{}, err
	}
	body, err := cleanBody(in.Body)
	if err != nil {
		return Ticket{}, err
	}
	if err := checkKey(in.Key); err != nil {
		return Ticket{}, err
	}
	if len(in.CopyMessages) > MaxCopied {
		return Ticket{}, fmt.Errorf("%w: at most %d messages can be copied", ErrBadRequest, MaxCopied)
	}
	copyIDs := make([]string, 0, len(in.CopyMessages))
	seen := map[string]bool{}
	for _, id := range in.CopyMessages {
		if !txhttp.ValidUUID(id) {
			return Ticket{}, fmt.Errorf("%w: copy_messages", ErrBadRequest)
		}
		if !seen[id] {
			seen[id] = true
			copyIDs = append(copyIDs, id)
		}
	}
	key := a.scoped(in.Key)
	now := s.now()

	var out Ticket
	err = s.run(ctx, a, func(ctx context.Context, tx pgx.Tx, q *supportdb.Queries, tenantID int64) error {
		src, err := load(ctx, q, a, tenantID, ticketUUID, true)
		if err != nil {
			return err
		}
		if _, err := a.sideOf(src); err != nil || src.RaisedTo != ToTenant {
			return ErrNotFound
		}
		var copies []supportdb.SupportTicketMessage
		if len(copyIDs) > 0 {
			if copies, err = q.ListMessagesByUUID(ctx, supportdb.ListMessagesByUUIDParams{TicketID: src.ID, Uuids: copyIDs}); err != nil {
				return fmt.Errorf("support: copy messages: %w", err)
			}
			if len(copies) != len(copyIDs) {
				return fmt.Errorf("%w: copy_messages names a message that is not on this ticket", ErrBadRequest)
			}
		}
		// A replay must be the same request: same source, subject, note and copied messages.
		replay := func(prev supportdb.SupportTicket) error {
			if prev.EscalatedFromID == nil || *prev.EscalatedFromID != src.ID || prev.Subject != subject {
				return ErrKeyConflict
			}
			note, err := q.GetMessageByKey(ctx, supportdb.GetMessageByKeyParams{TicketID: prev.ID, IdempotencyKey: key})
			if err != nil {
				return fmt.Errorf("support: load first message: %w", err)
			}
			if note.Body != body {
				return ErrKeyConflict
			}
			all, err := q.ListMessages(ctx, prev.ID)
			if err != nil {
				return fmt.Errorf("support: load messages: %w", err)
			}
			// Replies added since do not matter: only the copied messages belong to the request.
			copied := 0
			for _, m := range all {
				if m.Copied {
					copied++
				}
			}
			if copied != len(copies) {
				return ErrKeyConflict
			}
			for i, m := range copies {
				c, err := q.GetMessageByKey(ctx, supportdb.GetMessageByKeyParams{TicketID: prev.ID, IdempotencyKey: fmt.Sprintf("%s:copy:%d", key, i)})
				if errors.Is(err, pgx.ErrNoRows) {
					return ErrKeyConflict
				}
				if err != nil {
					return fmt.Errorf("support: load copy: %w", err)
				}
				if c.Body != m.Body {
					return ErrKeyConflict
				}
			}
			out, err = full(ctx, q, a, prev)
			out.Replayed = true
			return err
		}
		byKey := func() (supportdb.SupportTicket, error) {
			return q.GetTicketByKey(ctx, supportdb.GetTicketByKeyParams{TenantID: tenantID, IdempotencyKey: key})
		}
		if prev, err := byKey(); err == nil {
			return replay(prev)
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("support: load by key: %w", err)
		}
		if _, err := q.GetEscalationOf(ctx, supportdb.GetEscalationOfParams{SourceID: src.ID, TenantID: tenantID}); err == nil {
			return ErrAlreadyEscalated
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("support: escalation: %w", err)
		}
		if err := s.limitTickets(ctx, q, a, now); err != nil {
			return err
		}
		if err := s.limitMessages(ctx, q, a, now, 1); err != nil {
			return err
		}
		t, err := q.InsertTicket(ctx, supportdb.InsertTicketParams{TenantID: tenantID, RaisedTo: ToPlatform, RaisedByStaffID: &a.StaffID,
			RaisedByStaffUuid: &a.UUID, EscalatedFromID: &src.ID, EscalatedFromUuid: &src.Uuid, Subject: subject, IdempotencyKey: key, Now: now})
		if errors.Is(err, pgx.ErrNoRows) {
			prev, err := byKey()
			if err != nil {
				return fmt.Errorf("support: load by key: %w", err)
			}
			return replay(prev)
		}
		if err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.ConstraintName == escalatedOnce {
				return ErrAlreadyEscalated
			}
			return fmt.Errorf("support: insert ticket: %w", err)
		}
		if err := s.appendMessage(ctx, q, a, t, body, false, key, now); err != nil {
			return err
		}
		for i, m := range copies {
			if err := s.appendMessage(ctx, q, a, t, m.Body, true, fmt.Sprintf("%s:copy:%d", key, i), now); err != nil {
				return err
			}
		}
		if err := s.recordTransition(ctx, q, a, t, nil, StatusOpen, "created", now); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, a, tenantID, now, "support_ticket_escalated", src.ID,
			map[string]any{"platform_ticket": t.Uuid, "copied_messages": len(copies)}); err != nil {
			return err
		}
		if err := s.audit(ctx, tx, a, tenantID, now, "support_ticket_created", t.ID,
			map[string]any{"raised_to": ToPlatform, "escalated": true}); err != nil {
			return err
		}
		out, err = full(ctx, q, a, t)
		return err
	})
	return out, err
}
