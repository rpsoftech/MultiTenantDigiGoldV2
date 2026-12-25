package webhooks

import (
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/apikeys"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Routes mounts the owner's endpoints on the tenant scoped /v1 router. The signing secret is in the answer of the
// create and rotate calls and nowhere else.
// A platform user acting as the shop cannot create, change, rotate or test an endpoint.
//
//	GET    /admin/webhooks                          endpoints (url, types, status, secret hint) and the catalogue
//	POST   /admin/webhooks                          register an endpoint: the signing secret is returned once
//	PATCH  /admin/webhooks/:uuid                    change url, description, types or status (active, disabled)
//	POST   /admin/webhooks/:uuid/rotate-secret      new signing secret, returned once; the old one stops at once
//	POST   /admin/webhooks/:uuid/test               queue a webhook.test delivery
//	DELETE /admin/webhooks/:uuid                    remove: the secret is wiped, the log stays
//	GET    /admin/webhook-deliveries                the delivery log (?endpoint=&status=&limit=)
//	GET    /admin/webhook-deliveries/:uuid          one delivery with its tries
//	POST   /admin/webhook-deliveries/:uuid/resend   try a finished delivery again
func Routes(r fiber.Router, svc *Service, a *auth.Service, log *slog.Logger) {
	h := handlers{svc: svc, log: log}
	owner := []any{a.RequireAuth(), a.RequireRole(auth.RoleOwner)}
	g := r.Group("/admin/webhooks", owner...)
	g.Get("", h.list)
	g.Post("", auth.RefuseImpersonation, h.create)
	g.Patch("/:uuid", auth.RefuseImpersonation, h.update)
	g.Post("/:uuid/rotate-secret", auth.RefuseImpersonation, h.rotate)
	g.Post("/:uuid/test", auth.RefuseImpersonation, h.test)
	g.Delete("/:uuid", h.remove)
	d := r.Group("/admin/webhook-deliveries", owner...)
	d.Get("", h.deliveries)
	d.Get("/:uuid", h.delivery)
	d.Post("/:uuid/resend", h.resend)
}

// IntegrationRoutes mounts the routes for the tenant's own systems on the API key router (apikeys.Mount).
//
//	GET  /webhook-deliveries                  scope webhooks:read
//	POST /webhook-deliveries/:uuid/resend     scope webhooks:write
func IntegrationRoutes(ig fiber.Router, svc *Service, log *slog.Logger) {
	h := handlers{svc: svc, log: log}
	ig.Get("/webhook-deliveries", apikeys.RequireScope(apikeys.ScopeWebhooksRead), h.deliveries)
	ig.Post("/webhook-deliveries/:uuid/resend", apikeys.RequireScope(apikeys.ScopeWebhooksWrite), h.resend)
}

type handlers struct {
	svc *Service
	log *slog.Logger
}

type endpointJSON struct {
	UUID          string    `json:"uuid"`
	URL           string    `json:"url"`
	Description   string    `json:"description"`
	EventTypes    []string  `json:"event_types"`
	Status        string    `json:"status"`
	SecretHint    string    `json:"secret_hint"`
	SecretVersion int32     `json:"secret_version"`
	RotatedAt     time.Time `json:"rotated_at"`
	CreatedAt     time.Time `json:"created_at"`
}

func toEndpointJSON(e Endpoint) endpointJSON {
	if e.EventTypes == nil {
		e.EventTypes = []string{}
	}
	return endpointJSON{UUID: e.UUID, URL: e.URL, Description: e.Description, EventTypes: e.EventTypes, Status: e.Status,
		SecretHint: e.SecretHint, SecretVersion: e.SecretVersion, RotatedAt: e.RotatedAt, CreatedAt: e.CreatedAt}
}

type withSecret struct {
	endpointJSON
	// Secret is shown here and never again.
	Secret string `json:"secret"`
}

type deliveryJSON struct {
	UUID           string     `json:"uuid"`
	EndpointUUID   string     `json:"endpoint_uuid"`
	EventID        string     `json:"event_id"`
	EventType      string     `json:"event_type"`
	Status         string     `json:"status"`
	Attempts       int32      `json:"attempts"`
	Resends        int32      `json:"resends"`
	LastStatusCode *int32     `json:"last_status_code,omitempty"`
	LastError      string     `json:"last_error,omitempty"`
	CreatedAt      time.Time  `json:"created_at"`
	LastAttemptAt  *time.Time `json:"last_attempt_at,omitempty"`
	DeliveredAt    *time.Time `json:"delivered_at,omitempty"`
}

func toDeliveryJSON(d Delivery) deliveryJSON {
	return deliveryJSON{UUID: d.UUID, EndpointUUID: d.EndpointUUID, EventID: d.EventUUID, EventType: d.EventType, Status: d.Status,
		Attempts: d.Attempts, Resends: d.Resends, LastStatusCode: d.LastStatusCode, LastError: d.LastError, CreatedAt: d.CreatedAt,
		LastAttemptAt: d.LastAttemptAt, DeliveredAt: d.DeliveredAt}
}

func actor(c fiber.Ctx) Actor {
	if k, ok := apikeys.PrincipalFrom(c.Context()); ok {
		return Actor{APIKey: k.KeyUUID, IP: c.IP()}
	}
	p, _ := auth.PrincipalFrom(c.Context())
	return Actor{StaffID: p.StaffID, IP: c.IP()}
}

// fail maps a service error to an answer. Nothing internal is ever put in a 5xx.
func (h handlers) fail(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return txhttp.NotFound(c)
	case errors.Is(err, ErrBadInput):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrNotResendable):
		return httpx.Error(c, fiber.StatusConflict, "not_resendable", "the delivery is still being tried, or its endpoint is not active")
	case errors.Is(err, ErrNoKeys):
		return httpx.Error(c, fiber.StatusServiceUnavailable, "secrets_unavailable", "signing secrets cannot be stored on this server")
	}
	return txhttp.Internal(c, h.log, err)
}

func (h handlers) uuidParam(c fiber.Ctx) (string, bool) {
	id := c.Params("uuid")
	return id, txhttp.ValidUUID(id)
}

func (h handlers) list(c fiber.Ctx) error {
	rows, err := h.svc.List(c.Context())
	if err != nil {
		return h.fail(c, err)
	}
	out := make([]endpointJSON, 0, len(rows))
	for _, r := range rows {
		out = append(out, toEndpointJSON(r))
	}
	cat := make([]fiber.Map, 0, len(Catalogue))
	for _, e := range Catalogue {
		cat = append(cat, fiber.Map{"type": e.Type, "description": e.Description, "subscribable": e.Subscribable})
	}
	return c.JSON(fiber.Map{"items": out, "event_types": cat})
}

func (h handlers) create(c fiber.Ctx) error {
	var in struct {
		URL         string   `json:"url"`
		Description string   `json:"description"`
		EventTypes  []string `json:"event_types"`
	}
	if c.Bind().JSON(&in) != nil {
		return txhttp.BadBody(c)
	}
	ep, secret, err := h.svc.Create(c.Context(), actor(c), CreateInput{URL: in.URL, Description: in.Description, EventTypes: in.EventTypes})
	if err != nil {
		return h.fail(c, err)
	}
	c.Set("Cache-Control", "no-store")
	return c.Status(fiber.StatusCreated).JSON(withSecret{toEndpointJSON(ep), secret.Reveal()})
}

func (h handlers) update(c fiber.Ctx) error {
	id, ok := h.uuidParam(c)
	if !ok {
		return txhttp.NotFound(c)
	}
	var in struct {
		URL         *string   `json:"url"`
		Description *string   `json:"description"`
		EventTypes  *[]string `json:"event_types"`
		Status      *string   `json:"status"`
	}
	if c.Bind().JSON(&in) != nil {
		return txhttp.BadBody(c)
	}
	ep, err := h.svc.Update(c.Context(), actor(c), id, UpdateInput{URL: in.URL, Description: in.Description, EventTypes: in.EventTypes, Status: in.Status})
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toEndpointJSON(ep))
}

func (h handlers) rotate(c fiber.Ctx) error {
	id, ok := h.uuidParam(c)
	if !ok {
		return txhttp.NotFound(c)
	}
	ep, secret, err := h.svc.RotateSecret(c.Context(), actor(c), id)
	if err != nil {
		return h.fail(c, err)
	}
	c.Set("Cache-Control", "no-store")
	return c.JSON(withSecret{toEndpointJSON(ep), secret.Reveal()})
}

func (h handlers) test(c fiber.Ctx) error {
	id, ok := h.uuidParam(c)
	if !ok {
		return txhttp.NotFound(c)
	}
	d, err := h.svc.Test(c.Context(), actor(c), id)
	if err != nil {
		return h.fail(c, err)
	}
	return c.Status(fiber.StatusAccepted).JSON(fiber.Map{"delivery_uuid": d})
}

func (h handlers) remove(c fiber.Ctx) error {
	id, ok := h.uuidParam(c)
	if !ok {
		return txhttp.NotFound(c)
	}
	if err := h.svc.Delete(c.Context(), actor(c), id); err != nil {
		return h.fail(c, err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (h handlers) deliveries(c fiber.Ctx) error {
	f := DeliveryFilter{EndpointUUID: c.Query("endpoint"), Status: c.Query("status")}
	if f.EndpointUUID != "" && !txhttp.ValidUUID(f.EndpointUUID) {
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "endpoint must be a uuid")
	}
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 {
			return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "limit must be a positive number")
		}
		f.Limit = n
	}
	rows, err := h.svc.ListDeliveries(c.Context(), f)
	if err != nil {
		return h.fail(c, err)
	}
	out := make([]deliveryJSON, 0, len(rows))
	for _, r := range rows {
		out = append(out, toDeliveryJSON(r))
	}
	return c.JSON(fiber.Map{"items": out})
}

func (h handlers) delivery(c fiber.Ctx) error {
	id, ok := h.uuidParam(c)
	if !ok {
		return txhttp.NotFound(c)
	}
	d, attempts, err := h.svc.GetDelivery(c.Context(), id)
	if err != nil {
		return h.fail(c, err)
	}
	type attemptJSON struct {
		No         int32     `json:"attempt"`
		StartedAt  time.Time `json:"started_at"`
		DurationMS int32     `json:"duration_ms"`
		StatusCode *int32    `json:"status_code,omitempty"`
		Error      string    `json:"error,omitempty"`
	}
	as := make([]attemptJSON, 0, len(attempts))
	for _, a := range attempts {
		as = append(as, attemptJSON{a.No, a.StartedAt, a.DurationMS, a.StatusCode, a.Error})
	}
	return c.JSON(struct {
		deliveryJSON
		Log []attemptJSON `json:"attempt_log"`
	}{toDeliveryJSON(d), as})
}

func (h handlers) resend(c fiber.Ctx) error {
	id, ok := h.uuidParam(c)
	if !ok {
		return txhttp.NotFound(c)
	}
	if err := h.svc.Resend(c.Context(), actor(c), id); err != nil {
		return h.fail(c, err)
	}
	return c.Status(fiber.StatusAccepted).JSON(fiber.Map{"delivery_uuid": id, "status": "pending"})
}
