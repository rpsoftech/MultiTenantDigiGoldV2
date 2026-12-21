package fraud

import (
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Routes mounts the review endpoints on the tenant scoped /v1 router. The owner reviews flags and sets the limits.
//
//	GET  /admin/fraud/flags                  flags, newest first (?status=&rule=&customer=&limit=&cursor=)
//	GET  /admin/fraud/flags/:uuid            one flag with its decision record
//	POST /admin/fraud/flags/:uuid/resolve    close a flag with a note: {"resolution": "dismissed"|"confirmed", "note": "..."}
//	GET  /admin/fraud/settings               the limits in force and their version
//	PUT  /admin/fraud/settings               save new limits as the next version: {"settings": {...}, "note": "..."}
//	GET  /admin/fraud/settings/history       the saved versions, newest first
func Routes(r fiber.Router, svc *Service, a *auth.Service, log *slog.Logger) {
	h := handlers{svc: svc, log: log}
	g := r.Group("/admin/fraud", a.RequireAuth(), a.RequireRole(auth.RoleOwner))
	g.Get("/flags", h.list)
	g.Get("/flags/:uuid", h.get)
	g.Post("/flags/:uuid/resolve", h.resolve)
	g.Get("/settings", h.settings)
	g.Put("/settings", h.saveSettings)
	g.Get("/settings/history", h.history)
}

type handlers struct {
	svc *Service
	log *slog.Logger
}

type decisionJSON struct {
	UUID            string         `json:"uuid"`
	Decision        string         `json:"decision"`
	Hold            string         `json:"hold"`
	ReasonCode      string         `json:"reason_code"`
	RuleVersion     int32          `json:"rule_version"`
	SettingsVersion int32          `json:"settings_version"`
	Inputs          map[string]any `json:"inputs"`
	ActorType       string         `json:"actor_type"`
	Note            string         `json:"note,omitempty"`
	CreatedAt       time.Time      `json:"created_at"`
}

type flagJSON struct {
	UUID            string         `json:"uuid"`
	Rule            string         `json:"rule"`
	Severity        string         `json:"severity"`
	ReasonCode      string         `json:"reason_code"`
	RuleVersion     int32          `json:"rule_version"`
	SettingsVersion int32          `json:"settings_version"`
	Status          string         `json:"status"`
	Hold            string         `json:"hold"`
	Inputs          map[string]any `json:"inputs"`
	CustomerUUID    string         `json:"customer_uuid,omitempty"`
	SubjectUUID     string         `json:"withdrawal_uuid,omitempty"`
	CreatedAt       time.Time      `json:"created_at"`
	ResolvedAt      *time.Time     `json:"resolved_at,omitempty"`
	ResolutionNote  string         `json:"resolution_note,omitempty"`
	Decisions       []decisionJSON `json:"decisions,omitempty"`
}

func toFlagJSON(f Flag) flagJSON {
	out := flagJSON{UUID: f.UUID, Rule: f.Rule, Severity: f.Severity, ReasonCode: f.ReasonCode, RuleVersion: f.RuleVersion,
		SettingsVersion: f.SettingsVersion, Status: f.Status, Hold: f.Hold, Inputs: f.Inputs, CustomerUUID: f.CustomerUUID,
		SubjectUUID: f.SubjectUUID, CreatedAt: f.CreatedAt, ResolvedAt: f.ResolvedAt, ResolutionNote: f.ResolutionNote}
	for _, d := range f.Decisions {
		out.Decisions = append(out.Decisions, decisionJSON{UUID: d.UUID, Decision: d.Decision, Hold: d.Hold, ReasonCode: d.ReasonCode,
			RuleVersion: d.RuleVersion, SettingsVersion: d.SettingsVersion, Inputs: d.Inputs, ActorType: d.ActorType, Note: d.Note, CreatedAt: d.CreatedAt})
	}
	return out
}

type settingsJSON struct {
	Version   int32     `json:"version"`
	Default   bool      `json:"default"`
	Settings  Settings  `json:"settings"`
	Note      string    `json:"note,omitempty"`
	CreatedAt time.Time `json:"created_at,omitempty"`
}

func toSettingsJSON(v SettingsVersion) settingsJSON {
	return settingsJSON{Version: v.Version, Default: v.Default, Settings: v.Settings, Note: v.Note, CreatedAt: v.CreatedAt}
}

func (h handlers) fail(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return txhttp.NotFound(c)
	case errors.Is(err, ErrBadInput), errors.Is(err, ErrBadSettings):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrAlreadyResolved):
		return httpx.Error(c, fiber.StatusConflict, "already_resolved", "this flag was already resolved")
	}
	return txhttp.Internal(c, h.log, err)
}

func actor(c fiber.Ctx) Actor {
	p, _ := auth.PrincipalFrom(c.Context())
	return Actor{StaffID: p.StaffID, IP: c.IP()}
}

func (h handlers) list(c fiber.Ctx) error {
	limit, _ := strconv.Atoi(c.Query("limit"))
	var after int64
	if cur := c.Query("cursor"); cur != "" {
		n, err := strconv.ParseInt(cur, 10, 64)
		if err != nil || n < 0 {
			return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "cursor is not valid")
		}
		after = n
	}
	page, err := h.svc.List(c.Context(), ListFilter{Status: c.Query("status"), Rule: c.Query("rule"), CustomerUUID: c.Query("customer"), After: after, Limit: limit})
	if err != nil {
		return h.fail(c, err)
	}
	items := make([]flagJSON, 0, len(page.Flags))
	for _, f := range page.Flags {
		items = append(items, toFlagJSON(f))
	}
	out := fiber.Map{"items": items}
	if page.NextCursor > 0 {
		out["next_cursor"] = strconv.FormatInt(page.NextCursor, 10)
	}
	return c.JSON(out)
}

func (h handlers) get(c fiber.Ctx) error {
	f, err := h.svc.Get(c.Context(), c.Params("uuid"))
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toFlagJSON(f))
}

func (h handlers) resolve(c fiber.Ctx) error {
	var in struct {
		Resolution string `json:"resolution"`
		Note       string `json:"note"`
	}
	if c.Bind().JSON(&in) != nil {
		return txhttp.BadBody(c)
	}
	f, err := h.svc.Resolve(c.Context(), actor(c), c.Params("uuid"), in.Resolution, in.Note)
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toFlagJSON(f))
}

func (h handlers) settings(c fiber.Ctx) error {
	v, err := h.svc.GetSettings(c.Context())
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toSettingsJSON(v))
}

func (h handlers) saveSettings(c fiber.Ctx) error {
	// A field left out takes its built in default, so a save always states every limit.
	in := struct {
		Settings Settings `json:"settings"`
		Note     string   `json:"note"`
	}{Settings: Defaults()}
	if c.Bind().JSON(&in) != nil {
		return txhttp.BadBody(c)
	}
	v, err := h.svc.SaveSettings(c.Context(), actor(c), in.Settings, in.Note)
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toSettingsJSON(v))
}

func (h handlers) history(c fiber.Ctx) error {
	limit, _ := strconv.Atoi(c.Query("limit"))
	vs, err := h.svc.SettingsHistory(c.Context(), limit)
	if err != nil {
		return h.fail(c, err)
	}
	items := make([]settingsJSON, 0, len(vs))
	for _, v := range vs {
		items = append(items, toSettingsJSON(v))
	}
	return c.JSON(fiber.Map{"items": items})
}
