package apikeys

import (
	"errors"
	"log/slog"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Routes mounts the key management endpoints on the tenant scoped /v1 router. Only the shop owner may use them.
// The key is in the answer of the create call and nowhere else.
//
//	GET    /admin/api-keys         the keys of the tenant (prefix, scopes, status, last use)
//	POST   /admin/api-keys         make a key: the full key is returned once
//	DELETE /admin/api-keys/:uuid   revoke
//
// A platform user acting as the shop cannot make a key, which would outlive the session.
func Routes(r fiber.Router, svc *Service, a *auth.Service, log *slog.Logger) {
	h := handlers{svc: svc, log: log}
	g := r.Group("/admin/api-keys", a.RequireAuth(), a.RequireRole(auth.RoleOwner))
	g.Get("", h.list)
	g.Post("", auth.RefuseImpersonation, h.create)
	g.Delete("/:uuid", h.revoke)
}

type handlers struct {
	svc *Service
	log *slog.Logger
}

type infoJSON struct {
	UUID       string     `json:"uuid"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	Scopes     []string   `json:"scopes"`
	Status     string     `json:"status"`
	CreatedAt  time.Time  `json:"created_at"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
}

func toJSON(i Info) infoJSON {
	return infoJSON{UUID: i.UUID, Name: i.Name, Prefix: i.Prefix, Scopes: i.Scopes, Status: i.Status,
		CreatedAt: i.CreatedAt, RevokedAt: i.RevokedAt, LastUsedAt: i.LastUsedAt}
}

func actor(c fiber.Ctx) Actor {
	p, _ := auth.PrincipalFrom(c.Context())
	return Actor{StaffID: p.StaffID, IP: c.IP()}
}

func (h handlers) list(c fiber.Ctx) error {
	rows, err := h.svc.List(c.Context())
	if err != nil {
		return txhttp.Internal(c, h.log, err)
	}
	out := make([]infoJSON, 0, len(rows))
	for _, r := range rows {
		out = append(out, toJSON(r))
	}
	return c.JSON(fiber.Map{"items": out, "scopes": AllScopes})
}

func (h handlers) create(c fiber.Ctx) error {
	var in struct {
		Name   string   `json:"name"`
		Scopes []string `json:"scopes"`
	}
	if c.Bind().JSON(&in) != nil {
		return txhttp.BadBody(c)
	}
	info, secret, err := h.svc.Create(c.Context(), actor(c), in.Name, in.Scopes)
	switch {
	case err == nil:
		c.Set("Cache-Control", "no-store")
		return c.Status(fiber.StatusCreated).JSON(struct {
			infoJSON
			Key string `json:"key"`
		}{toJSON(info), secret.Reveal()})
	case errors.Is(err, ErrBadName), errors.Is(err, ErrBadScope):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", err.Error())
	}
	return txhttp.Internal(c, h.log, err)
}

func (h handlers) revoke(c fiber.Ctx) error {
	if !txhttp.ValidUUID(c.Params("uuid")) {
		return txhttp.NotFound(c)
	}
	info, err := h.svc.Revoke(c.Context(), actor(c), c.Params("uuid"))
	switch {
	case err == nil:
		return c.JSON(toJSON(info))
	case errors.Is(err, ErrNotFound):
		return txhttp.NotFound(c)
	}
	return txhttp.Internal(c, h.log, err)
}

// IntegrationPrefix is where the routes for a tenant's own systems live. They are outside /v1 because /v1 finds
// the tenant from the host, and these routes find it from the key.
const IntegrationPrefix = "/integration/v1"

// Mount returns the key authenticated router. Modules add their routes to it with RequireScope in front.
// It also serves GET /whoami, which any valid key may call: what the key is, its scopes and its tenant.
func Mount(app fiber.Router, svc *Service, log *slog.Logger) fiber.Router {
	ig := app.Group(IntegrationPrefix, svc.RequireKey(log))
	ig.Get("/whoami", func(c fiber.Ctx) error {
		p, _ := PrincipalFrom(c.Context())
		return c.JSON(fiber.Map{"key_uuid": p.KeyUUID, "prefix": p.Prefix, "scopes": p.Scopes, "tenant_uuid": p.TenantUUID})
	})
	return ig
}
