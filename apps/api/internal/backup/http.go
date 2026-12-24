package backup

import (
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Routes mounts the tenant export routes on the tenant scoped /v1 router. Only the owner may ask for, list and
// fetch a link to an export: it holds every customer record of the shop. Every query runs in the tenant's own
// transaction, so an export of another tenant is never visible, whatever uuid is asked for.
//
//	POST /admin/exports                  ask for an export now (Idempotency-Key required); the worker builds it
//	GET  /admin/exports                  the tenant's exports, newest first (limit)
//	GET  /admin/exports/:uuid            one export
//	POST /admin/exports/:uuid/link       a signed download link that expires
//	GET  /exports/download?token=...     download with a link; the link is the credential, so no login is needed
func Routes(r fiber.Router, svc *Service, a *auth.Service, log *slog.Logger) {
	h := handlers{svc: svc, log: log}
	g := r.Group("/admin/exports", a.RequireAuth(), a.RequireRole(auth.RoleOwner))
	g.Post("", h.create)
	g.Get("", h.list)
	g.Get("/:uuid", h.get)
	g.Post("/:uuid/link", auth.RefuseImpersonation, h.link)
	r.Get("/exports/download", h.download)
}

type handlers struct {
	svc *Service
	log *slog.Logger
}

type exportJSON struct {
	UUID        string         `json:"uuid"`
	Kind        string         `json:"kind"`
	Date        string         `json:"date"`
	Status      string         `json:"status"`
	SizeBytes   int64          `json:"size_bytes,omitempty"`
	SHA256      string         `json:"sha256,omitempty"`
	TableRows   map[string]int `json:"table_rows,omitempty"`
	FailureCode string         `json:"failure_code,omitempty"`
	CreatedAt   time.Time      `json:"created_at"`
	CompletedAt *time.Time     `json:"completed_at,omitempty"`
	ExpiresAt   time.Time      `json:"expires_at"`
}

func toJSON(e Export) exportJSON {
	out := exportJSON{UUID: e.UUID, Kind: e.Kind, Date: e.Date, Status: e.Status, SizeBytes: e.SizeBytes, SHA256: e.SHA256,
		TableRows: e.TableRows, FailureCode: e.FailureCode, CreatedAt: e.CreatedAt.UTC(), ExpiresAt: e.ExpiresAt.UTC()}
	if e.CompletedAt != nil {
		t := e.CompletedAt.UTC()
		out.CompletedAt = &t
	}
	return out
}

func caller(c fiber.Ctx) Caller {
	p, _ := auth.PrincipalFrom(c.Context())
	return Caller{StaffID: p.StaffID, IP: c.IP()}
}

func (h handlers) create(c fiber.Ctx) error {
	key, ok := txhttp.IdempotencyKey(c)
	if !ok {
		return txhttp.MissingKey(c)
	}
	e, created, err := h.svc.Request(c.Context(), caller(c), key)
	if errors.Is(err, ErrTooManyPending) {
		return httpx.Error(c, fiber.StatusTooManyRequests, "too_many_pending", "this shop already has exports waiting; try again when one has finished")
	}
	if err != nil {
		return txhttp.Internal(c, h.log, err)
	}
	status := fiber.StatusOK
	if created {
		status = fiber.StatusAccepted
	}
	return c.Status(status).JSON(toJSON(e))
}

func (h handlers) list(c fiber.Ctx) error {
	limit := 0
	if v := c.Query("limit"); v != "" {
		var err error
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > MaxListLimit {
			return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "limit must be between 1 and "+strconv.Itoa(MaxListLimit))
		}
	}
	rows, err := h.svc.List(c.Context(), limit)
	if err != nil {
		return txhttp.Internal(c, h.log, err)
	}
	out := make([]exportJSON, 0, len(rows))
	for _, r := range rows {
		out = append(out, toJSON(r))
	}
	return c.JSON(fiber.Map{"items": out})
}

func (h handlers) get(c fiber.Ctx) error {
	id := c.Params("uuid")
	if !txhttp.ValidUUID(id) {
		return txhttp.NotFound(c)
	}
	e, err := h.svc.Get(c.Context(), id)
	switch {
	case err == nil:
		return c.JSON(toJSON(e))
	case errors.Is(err, ErrNotFound):
		return txhttp.NotFound(c)
	}
	return txhttp.Internal(c, h.log, err)
}

func (h handlers) link(c fiber.Ctx) error {
	id := c.Params("uuid")
	if !txhttp.ValidUUID(id) {
		return txhttp.NotFound(c)
	}
	t, ok := tenancy.FromContext(c.Context())
	if !ok {
		return httpx.Error(c, fiber.StatusInternalServerError, "no_tenant", "tenant missing")
	}
	l, err := h.svc.IssueLink(c.Context(), caller(c), t.UUID, id)
	switch {
	case err == nil:
		return c.JSON(fiber.Map{"url": "/v1/exports/download?token=" + l.Token, "expires_at": l.ExpiresAt})
	case errors.Is(err, ErrNotFound):
		return txhttp.NotFound(c)
	case errors.Is(err, ErrNotReady):
		return httpx.Error(c, fiber.StatusConflict, "not_ready", "this export is not ready or has expired")
	case errors.Is(err, ErrNoLinkSecret):
		return httpx.Error(c, fiber.StatusServiceUnavailable, "links_off", "export links are not set up")
	}
	return txhttp.Internal(c, h.log, err)
}

func (h handlers) download(c fiber.Ctx) error {
	t, ok := tenancy.FromContext(c.Context())
	if !ok {
		return httpx.Error(c, fiber.StatusInternalServerError, "no_tenant", "tenant missing")
	}
	name, body, err := h.svc.Download(c.Context(), t.UUID, c.Query("token"), c.IP())
	switch {
	case err == nil:
		c.Set("Content-Type", "application/zip")
		c.Set("Content-Disposition", `attachment; filename="`+name+`"`)
		c.Set("Cache-Control", "no-store")
		return c.Send(body)
	case errors.Is(err, ErrBadLink):
		return httpx.Error(c, fiber.StatusForbidden, "bad_link", "this link is not valid or has expired")
	}
	return txhttp.Internal(c, h.log, err)
}
