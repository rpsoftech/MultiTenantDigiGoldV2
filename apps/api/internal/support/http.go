package support

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// maxRequestBody caps what a ticket route reads: a body of 4000 characters is at most 16 KB in UTF-8, plus the
// subject, the list of copied messages and the JSON around them.
const maxRequestBody = 32 << 10

// Routes mounts the tenant scoped ticket endpoints on the /v1 router. They serve customers and tenant staff; what a
// caller may do follows from who they are (see the package comment). Tenant staff write to the platform with the same
// POST /support/tickets a customer uses to write to the tenant.
//
//	GET  /support/tickets                  list (staff: ?scope=tenant|platform)
//	POST /support/tickets                  open a ticket (Idempotency-Key required)
//	GET  /support/tickets/:uuid            one ticket with its messages and history
//	POST /support/tickets/:uuid/replies    add a reply (Idempotency-Key required)
//	POST /support/tickets/:uuid/status     change the status
//	POST /support/tickets/:uuid/escalate   tenant staff: make a ticket to the platform from a customer ticket
func Routes(r fiber.Router, svc *Service, a *auth.Service) {
	h := handlers{svc: svc, log: svc.Log}
	g := r.Group("/support", a.RequireAuth(), limitBody)
	g.Get("/tickets", h.list(h.tenantActor))
	g.Post("/tickets", h.create(h.tenantActor))
	g.Get("/tickets/:uuid", h.get(h.tenantActor))
	g.Post("/tickets/:uuid/replies", h.reply(h.tenantActor))
	g.Post("/tickets/:uuid/status", h.move(h.tenantActor))
	g.Post("/tickets/:uuid/escalate", h.escalate)
}

// PlatformRoutes mounts the endpoints of platform support users under /platform/v1/support. They are not tenant scoped:
// the tenant of a ticket is part of what they read. authn must authenticate a platform user and put the result in the
// request context with WithPlatformUser; without it the routes are not mounted. Only tickets raised to the platform
// are reachable, whatever the caller asks for.
//
//	GET  /support/tickets                  list (?status=, ?tenant=)
//	GET  /support/tickets/:uuid            one ticket (audited in the tenant's trail)
//	POST /support/tickets/:uuid/replies    answer (Idempotency-Key required)
//	POST /support/tickets/:uuid/status     change the status
func PlatformRoutes(r fiber.Router, svc *Service, authn fiber.Handler) {
	h := handlers{svc: svc, log: svc.Log}
	pg := r.Group("/support", authn, limitBody)
	pg.Get("/tickets", h.list(h.platformActor))
	pg.Get("/tickets/:uuid", h.get(h.platformActor))
	pg.Post("/tickets/:uuid/replies", h.reply(h.platformActor))
	pg.Post("/tickets/:uuid/status", h.move(h.platformActor))
}

// PlatformUser is a signed in platform support user. The platform's own sign in puts it in the context.
type PlatformUser struct {
	UUID string
	// Role is staff_users.platform_role: PlatformSupport or PlatformGod.
	Role string
}

type platformKey struct{}

// WithPlatformUser returns a context that carries the platform user of the request.
func WithPlatformUser(ctx context.Context, u PlatformUser) context.Context {
	return context.WithValue(ctx, platformKey{}, u)
}

func platformUserFrom(ctx context.Context) (PlatformUser, bool) {
	u, ok := ctx.Value(platformKey{}).(PlatformUser)
	return u, ok
}

func limitBody(c fiber.Ctx) error {
	if len(c.Body()) > maxRequestBody {
		return httpx.Error(c, fiber.StatusRequestEntityTooLarge, "too_large", "the request is too large")
	}
	return c.Next()
}

type handlers struct {
	svc *Service
	log *slog.Logger
}

type actorFunc func(c fiber.Ctx) (Actor, bool)

func (h handlers) tenantActor(c fiber.Ctx) (Actor, bool) {
	p, ok := auth.PrincipalFrom(c.Context())
	if !ok {
		return Actor{}, false
	}
	switch p.Type {
	case auth.SubjectCustomer:
		return Actor{Type: ActorCustomer, UUID: p.SubjectUUID, CustomerID: p.CustomerID, IP: c.IP()}, true
	case auth.SubjectStaff:
		return Actor{Type: ActorTenantStaff, UUID: p.SubjectUUID, Role: p.Role, StaffID: p.StaffID, IP: c.IP()}, true
	}
	return Actor{}, false
}

func (h handlers) platformActor(c fiber.Ctx) (Actor, bool) {
	u, ok := platformUserFrom(c.Context())
	if !ok {
		return Actor{}, false
	}
	return Actor{Type: ActorPlatformSupport, UUID: u.UUID, Role: u.Role, IP: c.IP()}, true
}

// ---------------------------------------------------------------- json

type messageJSON struct {
	UUID       string    `json:"uuid"`
	AuthorType string    `json:"author_type"`
	AuthorUUID string    `json:"author_uuid,omitempty"`
	Mine       bool      `json:"mine"`
	Body       string    `json:"body"`
	Copied     bool      `json:"copied,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

type transitionJSON struct {
	From      string    `json:"from,omitempty"`
	To        string    `json:"to"`
	Cause     string    `json:"cause"`
	ActorType string    `json:"actor_type"`
	CreatedAt time.Time `json:"created_at"`
}

type ticketJSON struct {
	UUID           string           `json:"uuid"`
	RaisedTo       string           `json:"raised_to"`
	Subject        string           `json:"subject"`
	Status         string           `json:"status"`
	TenantUUID     string           `json:"tenant_uuid,omitempty"`
	CustomerUUID   string           `json:"customer_uuid,omitempty"`
	RaisedByUUID   string           `json:"raised_by_uuid,omitempty"`
	Escalated      bool             `json:"escalated,omitempty"`
	EscalatedFrom  string           `json:"escalated_from,omitempty"`
	EscalatedTo    string           `json:"escalated_to,omitempty"`
	CreatedAt      time.Time        `json:"created_at"`
	UpdatedAt      time.Time        `json:"updated_at"`
	LastActivityAt time.Time        `json:"last_activity_at"`
	ResolvedAt     *time.Time       `json:"resolved_at,omitempty"`
	ClosedAt       *time.Time       `json:"closed_at,omitempty"`
	ReopenCount    int              `json:"reopen_count"`
	Messages       []messageJSON    `json:"messages,omitempty"`
	History        []transitionJSON `json:"history,omitempty"`
}

func toJSON(t Ticket) ticketJSON {
	out := ticketJSON{UUID: t.UUID, RaisedTo: t.RaisedTo, Subject: t.Subject, Status: t.Status, TenantUUID: t.TenantUUID,
		CustomerUUID: t.CustomerUUID, RaisedByUUID: t.RaisedByUUID, Escalated: t.Escalated, EscalatedFrom: t.EscalatedFrom,
		EscalatedTo: t.EscalatedTo, CreatedAt: t.CreatedAt, UpdatedAt: t.UpdatedAt, LastActivityAt: t.LastActivityAt,
		ResolvedAt: t.ResolvedAt, ClosedAt: t.ClosedAt, ReopenCount: t.ReopenCount}
	for _, m := range t.Messages {
		out.Messages = append(out.Messages, messageJSON{UUID: m.UUID, AuthorType: m.AuthorType, AuthorUUID: m.AuthorUUID, Mine: m.Mine,
			Body: m.Body, Copied: m.Copied, CreatedAt: m.CreatedAt})
	}
	for _, x := range t.History {
		out.History = append(out.History, transitionJSON{From: x.From, To: x.To, Cause: x.Cause, ActorType: x.ActorType, CreatedAt: x.CreatedAt})
	}
	return out
}

// ---------------------------------------------------------------- handlers

func (h handlers) list(who actorFunc) fiber.Handler {
	return func(c fiber.Ctx) error {
		a, ok := who(c)
		if !ok {
			return h.fail(c, ErrForbidden)
		}
		limit := 0
		if raw := c.Query("limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				return h.fail(c, fmt.Errorf("%w: limit must be a whole number of 1 or more", ErrBadRequest))
			}
			limit = n
		}
		tickets, next, err := h.svc.List(c.Context(), a, ListFilter{Status: c.Query("status"), Scope: c.Query("scope"),
			TenantUUID: c.Query("tenant"), After: c.Query("after"), Limit: limit})
		if err != nil {
			return h.fail(c, err)
		}
		items := make([]ticketJSON, 0, len(tickets))
		for _, t := range tickets {
			items = append(items, toJSON(t))
		}
		out := fiber.Map{"items": items}
		if next != "" {
			out["next"] = next
		}
		return c.JSON(out)
	}
}

func (h handlers) create(who actorFunc) fiber.Handler {
	return func(c fiber.Ctx) error {
		a, ok := who(c)
		if !ok {
			return h.fail(c, ErrForbidden)
		}
		key, ok := txhttp.IdempotencyKey(c)
		if !ok {
			return txhttp.MissingKey(c)
		}
		var in struct {
			Subject string `json:"subject"`
			Body    string `json:"body"`
		}
		if c.Bind().JSON(&in) != nil {
			return txhttp.BadBody(c)
		}
		t, err := h.svc.Create(c.Context(), a, CreateInput{Subject: in.Subject, Body: in.Body, Key: key})
		return h.written(c, t, err)
	}
}

func (h handlers) get(who actorFunc) fiber.Handler {
	return func(c fiber.Ctx) error {
		a, ok := who(c)
		if !ok {
			return h.fail(c, ErrForbidden)
		}
		t, err := h.svc.Get(c.Context(), a, c.Params("uuid"))
		if err != nil {
			return h.fail(c, err)
		}
		return c.JSON(toJSON(t))
	}
}

func (h handlers) reply(who actorFunc) fiber.Handler {
	return func(c fiber.Ctx) error {
		a, ok := who(c)
		if !ok {
			return h.fail(c, ErrForbidden)
		}
		key, ok := txhttp.IdempotencyKey(c)
		if !ok {
			return txhttp.MissingKey(c)
		}
		var in struct {
			Body string `json:"body"`
		}
		if c.Bind().JSON(&in) != nil {
			return txhttp.BadBody(c)
		}
		t, err := h.svc.Reply(c.Context(), a, c.Params("uuid"), ReplyInput{Body: in.Body, Key: key})
		return h.written(c, t, err)
	}
}

func (h handlers) move(who actorFunc) fiber.Handler {
	return func(c fiber.Ctx) error {
		a, ok := who(c)
		if !ok {
			return h.fail(c, ErrForbidden)
		}
		var in struct {
			Status string `json:"status"`
		}
		if c.Bind().JSON(&in) != nil {
			return txhttp.BadBody(c)
		}
		t, err := h.svc.Move(c.Context(), a, c.Params("uuid"), in.Status)
		if err != nil {
			return h.fail(c, err)
		}
		return c.JSON(toJSON(t))
	}
}

func (h handlers) escalate(c fiber.Ctx) error {
	a, ok := h.tenantActor(c)
	if !ok {
		return h.fail(c, ErrForbidden)
	}
	key, ok := txhttp.IdempotencyKey(c)
	if !ok {
		return txhttp.MissingKey(c)
	}
	var in struct {
		Subject      string   `json:"subject"`
		Body         string   `json:"body"`
		CopyMessages []string `json:"copy_messages"`
	}
	if c.Bind().JSON(&in) != nil {
		return txhttp.BadBody(c)
	}
	t, err := h.svc.Escalate(c.Context(), a, c.Params("uuid"), EscalateInput{Subject: in.Subject, Body: in.Body, CopyMessages: in.CopyMessages, Key: key})
	return h.written(c, t, err)
}

// written answers a call that creates something: 201 the first time, 200 for a repeat of it.
func (h handlers) written(c fiber.Ctx, t Ticket, err error) error {
	if err != nil {
		return h.fail(c, err)
	}
	status := fiber.StatusCreated
	if t.Replayed {
		status = fiber.StatusOK
	}
	return c.Status(status).JSON(toJSON(t))
}

func (h handlers) fail(c fiber.Ctx, err error) error {
	var rl *RateLimitedError
	switch {
	case errors.As(err, &rl):
		c.Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(rl.RetryAfter.Seconds())))))
		return httpx.Error(c, fiber.StatusTooManyRequests, "rate_limited", "too many messages, try again later")
	case errors.Is(err, ErrNotFound):
		return txhttp.NotFound(c)
	case errors.Is(err, ErrForbidden):
		return httpx.Error(c, fiber.StatusForbidden, "forbidden", "not allowed")
	case errors.Is(err, ErrBadRequest):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrKeyConflict):
		return httpx.Error(c, fiber.StatusConflict, "idempotency_key_reused", "this Idempotency-Key was used for a different request")
	case errors.Is(err, ErrClosed):
		return httpx.Error(c, fiber.StatusConflict, "ticket_closed", "this ticket is closed: open a new one")
	case errors.Is(err, ErrReopenWindow):
		return httpx.Error(c, fiber.StatusConflict, "reopen_window_passed", "this ticket was resolved too long ago to reopen: open a new one")
	case errors.Is(err, ErrIllegalTransition):
		return httpx.Error(c, fiber.StatusConflict, "illegal_transition", "the ticket cannot move to that status")
	case errors.Is(err, ErrAlreadyEscalated):
		return httpx.Error(c, fiber.StatusConflict, "already_escalated", "this ticket was already escalated")
	}
	// The cause is logged with the request id by the caller's logger; the answer never repeats it.
	return txhttp.Internal(c, h.log, err)
}
