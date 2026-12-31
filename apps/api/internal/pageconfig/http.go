package pageconfig

import (
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// PublicRoutes mounts the read the web app renders from. The tenant comes from the request domain.
//
//	GET /page-config   the live config, or the default for a tenant that saved nothing
func PublicRoutes(r fiber.Router, svc *Service, log *slog.Logger) {
	h := handlers{svc: svc, log: log}
	r.Get("/page-config", h.live)
}

// TenantRoutes mounts the read the mobile app loads its pages from. The tenant comes from the uuid in the path, not
// from the domain, so r is a /v1 router without the domain middleware. Only what PublicRoutes shows is shown.
//
//	GET /v1/tenants/:tenant_uuid/page-config
func TenantRoutes(r fiber.Router, tenants tenancy.UUIDStore, svc *Service, log *slog.Logger) {
	h := handlers{svc: svc, log: log}
	r.Get("/tenants/:tenant_uuid/page-config", func(c fiber.Ctx) error {
		id, err := uuid.Parse(c.Params("tenant_uuid"))
		if err != nil {
			return unknownShop(c)
		}
		t, err := tenants.ByUUID(c.Context(), id.String())
		if errors.Is(err, tenancy.ErrNotFound) {
			return unknownShop(c)
		}
		if err != nil {
			return txhttp.Internal(c, h.log, err)
		}
		// A read, so a lapsed shop is served and any other state than active is refused.
		if t.Check(c.Method()) != nil {
			return httpx.Error(c, fiber.StatusForbidden, "tenant_suspended", "this shop is suspended")
		}
		c.SetContext(db.WithTenantID(tenancy.NewContext(c.Context(), t), t.ID))
		return h.live(c)
	})
}

func unknownShop(c fiber.Ctx) error {
	return httpx.Error(c, fiber.StatusNotFound, "tenant_not_found", "unknown shop")
}

// AdminRoutes mounts version management for the shop owner.
//
//	GET  /admin/page-config/versions                    saved versions, newest first
//	GET  /admin/page-config/versions/:version           one version with its config
//	PUT  /admin/page-config                             save a new live version
//	POST /admin/page-config/versions/:version/restore   save a copy of an older version
func AdminRoutes(r fiber.Router, svc *Service, a *auth.Service, log *slog.Logger) {
	h := handlers{svc: svc, log: log, actor: staffActor}
	g := r.Group("/admin/page-config", a.RequireAuth(), a.RequireRole(auth.RoleOwner))
	g.Put("", h.save)
	g.Get("/versions", h.list)
	g.Get("/versions/:version", h.get)
	g.Post("/versions/:version/restore", h.restore)
}

// PlatformRoutes mounts the appearance of one tenant for platform users. mw authenticates the caller and puts the
// tenant in the context (tenancy.NewContext and db.WithTenantID); actor names who saves.
//
//	GET  /page-config                             the live config
//	GET  /page-config/versions                    saved versions, newest first
//	GET  /page-config/versions/:version           one version with its config
//	PUT  /page-config                             save a new live version
//	POST /page-config/versions/:version/restore   save a copy of an older version
func PlatformRoutes(pt fiber.Router, svc *Service, log *slog.Logger, actor func(fiber.Ctx) Actor, mw ...any) {
	h := handlers{svc: svc, log: log, actor: actor}
	with := func(f fiber.Handler) (any, []any) {
		all := append(append([]any{}, mw...), f)
		return all[0], all[1:]
	}
	first, rest := with(h.live)
	pt.Get("/page-config", first, rest...)
	first, rest = with(h.save)
	pt.Put("/page-config", first, rest...)
	first, rest = with(h.list)
	pt.Get("/page-config/versions", first, rest...)
	first, rest = with(h.get)
	pt.Get("/page-config/versions/:version", first, rest...)
	first, rest = with(h.restore)
	pt.Post("/page-config/versions/:version/restore", first, rest...)
}

type handlers struct {
	svc   *Service
	log   *slog.Logger
	actor func(fiber.Ctx) Actor
}

type versionJSON struct {
	TenantID      string          `json:"tenant_id,omitempty"`
	Version       int32           `json:"version"`
	SchemaVersion int32           `json:"schema_version"`
	PublishedAt   *time.Time      `json:"published_at,omitempty"`
	Live          bool            `json:"live"`
	Config        json.RawMessage `json:"config,omitempty"`
	// Only on the live config: whether the web and mobile apps show savings plans.
	SIPEnabled *bool `json:"sip_enabled,omitempty"`
}

func toJSON(v Version) versionJSON {
	out := versionJSON{Version: v.Version, SchemaVersion: v.SchemaVersion, Live: v.Live, Config: v.Config}
	if !v.PublishedAt.IsZero() {
		out.PublishedAt = &v.PublishedAt
	}
	return out
}

func (h handlers) live(c fiber.Ctx) error {
	t, ok := tenancy.FromContext(c.Context())
	if !ok {
		return httpx.Error(c, fiber.StatusInternalServerError, "no_tenant", "tenant missing")
	}
	v, err := h.svc.Live(c.Context(), t.Name)
	if err != nil {
		return txhttp.Internal(c, h.log, err)
	}
	out := toJSON(v)
	out.TenantID = t.UUID
	sips := !h.svc.SIPDisabled
	out.SIPEnabled = &sips
	// A save must show on the next page load.
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.JSON(out)
}

func (h handlers) list(c fiber.Ctx) error {
	rows, err := h.svc.List(c.Context())
	if err != nil {
		return txhttp.Internal(c, h.log, err)
	}
	out := make([]versionJSON, 0, len(rows))
	for _, v := range rows {
		out = append(out, toJSON(v))
	}
	return c.JSON(fiber.Map{"items": out})
}

func versionParam(c fiber.Ctx) (int32, bool) {
	n, err := strconv.ParseInt(c.Params("version"), 10, 32)
	return int32(n), err == nil && n > 0
}

func (h handlers) get(c fiber.Ctx) error {
	n, ok := versionParam(c)
	if !ok {
		return txhttp.NotFound(c)
	}
	v, err := h.svc.Get(c.Context(), n)
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toJSON(v))
}

type changeBody struct {
	BaseVersion *int32          `json:"base_version"`
	Config      json.RawMessage `json:"config"`
}

func staffActor(c fiber.Ctx) Actor {
	p, _ := auth.PrincipalFrom(c.Context())
	return Actor{StaffID: p.StaffID, IP: c.IP()}
}

func (h handlers) save(c fiber.Ctx) error {
	var in changeBody
	if c.Bind().JSON(&in) != nil || in.BaseVersion == nil || *in.BaseVersion < 0 || len(in.Config) == 0 {
		return txhttp.BadBody(c)
	}
	v, err := h.svc.Save(c.Context(), h.actor(c), *in.BaseVersion, in.Config)
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toJSON(v))
}

func (h handlers) restore(c fiber.Ctx) error {
	n, ok := versionParam(c)
	if !ok {
		return txhttp.NotFound(c)
	}
	var in changeBody
	if c.Bind().JSON(&in) != nil || in.BaseVersion == nil || *in.BaseVersion < 0 {
		return txhttp.BadBody(c)
	}
	v, err := h.svc.Restore(c.Context(), h.actor(c), *in.BaseVersion, n)
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toJSON(v))
}

func (h handlers) fail(c fiber.Ctx, err error) error {
	var invalid *ValidationError
	switch {
	case errors.As(err, &invalid):
		return httpx.Error(c, fiber.StatusBadRequest, "invalid_config", invalid.Error())
	case errors.Is(err, ErrNotFound):
		return txhttp.NotFound(c)
	case errors.Is(err, ErrConflict):
		return httpx.Error(c, fiber.StatusConflict, "version_conflict", "the live version has changed, reload and try again")
	}
	return txhttp.Internal(c, h.log, err)
}
