package tenantconfig

import (
	"errors"
	"log/slog"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Routes mounts the credential endpoints on the tenant scoped /v1 router. Only the shop owner may use them.
// Credentials go in and never come out: every response is the masked Status.
//
//	GET    /admin/provider-configs         the slots of the tenant (hint, version, rotation time)
//	PUT    /admin/provider-configs/:kind   set or rotate the credentials of a kind
//	DELETE /admin/provider-configs/:kind   revoke: the credentials are destroyed
func Routes(r fiber.Router, svc *Service, a *auth.Service, log *slog.Logger) {
	h := handlers{svc: svc, log: log}
	g := r.Group("/admin/provider-configs", a.RequireAuth(), a.RequireRole(auth.RoleOwner))
	g.Get("", h.list)
	g.Put("/:kind", h.set)
	g.Delete("/:kind", h.revoke)
}

type handlers struct {
	svc *Service
	log *slog.Logger
}

type statusJSON struct {
	UUID      string     `json:"uuid"`
	Kind      string     `json:"kind"`
	Provider  string     `json:"provider"`
	Status    string     `json:"status"`
	Hint      string     `json:"hint,omitempty"`
	Version   int32      `json:"version"`
	RotatedAt time.Time  `json:"rotated_at"`
	RevokedAt *time.Time `json:"revoked_at,omitempty"`
}

func toJSON(s Status) statusJSON {
	return statusJSON{UUID: s.UUID, Kind: string(s.Kind), Provider: s.Provider, Status: s.Status, Hint: s.Hint,
		Version: s.Version, RotatedAt: s.RotatedAt, RevokedAt: s.RevokedAt}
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
	out := make([]statusJSON, 0, len(rows))
	for _, r := range rows {
		out = append(out, toJSON(r))
	}
	return c.JSON(fiber.Map{"items": out})
}

func (h handlers) set(c fiber.Ctx) error {
	var in struct {
		Provider    string            `json:"provider"`
		Credentials map[string]string `json:"credentials"`
	}
	if c.Bind().JSON(&in) != nil {
		return txhttp.BadBody(c)
	}
	st, err := h.svc.Set(c.Context(), actor(c), Kind(c.Params("kind")), in.Provider, Creds(in.Credentials))
	switch {
	case err == nil:
		return c.JSON(toJSON(st))
	case errors.Is(err, ErrBadKind):
		return txhttp.NotFound(c)
	case errors.Is(err, ErrBadProvider), errors.Is(err, ErrBadField):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, db.ErrNoTenant):
		return httpx.Error(c, fiber.StatusInternalServerError, "no_tenant", "tenant missing")
	}
	return txhttp.Internal(c, h.log, err)
}

func (h handlers) revoke(c fiber.Ctx) error {
	st, err := h.svc.Revoke(c.Context(), actor(c), Kind(c.Params("kind")))
	switch {
	case err == nil:
		return c.JSON(toJSON(st))
	case errors.Is(err, ErrBadKind), errors.Is(err, ErrNotFound):
		return txhttp.NotFound(c)
	}
	return txhttp.Internal(c, h.log, err)
}
