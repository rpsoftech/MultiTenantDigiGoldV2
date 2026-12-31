package pricing

import (
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
)

type adminHandlers struct {
	admin *Admin
	log   *slog.Logger
}

type savedJSON struct {
	Metal Metal `json:"metal"`
	Editable
	UpdatedAt time.Time `json:"updated_at"`
}

func savedToJSON(s Saved) savedJSON {
	return savedJSON{Metal: s.Metal, Editable: s.Editable, UpdatedAt: s.UpdatedAt.UTC()}
}

func (h adminHandlers) list(c fiber.Ctx) error {
	rows, err := h.admin.List(c.Context())
	if err != nil {
		return h.internal(c, err)
	}
	out := make([]savedJSON, 0, len(rows))
	for _, s := range rows {
		out = append(out, savedToJSON(s))
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.JSON(fiber.Map{"items": out})
}

func (h adminHandlers) internal(c fiber.Ctx, err error) error {
	h.log.ErrorContext(c.Context(), "pricing settings failed", "error", err, "path", c.Path())
	return httpx.Error(c, fiber.StatusInternalServerError, "internal", "internal error")
}

func badBody(c fiber.Ctx) error {
	return httpx.Error(c, fiber.StatusBadRequest, "bad_body", "invalid request body")
}

// saveBody uses pointers so that a field left out is refused instead of read as zero or false. Numbers must be
// whole: a decimal does not bind.
type saveBody struct {
	BaseUpdatedAt   json.RawMessage `json:"base_updated_at"` // required: null when the metal has no settings
	Mode            *Mode           `json:"mode"`
	FixedRatePaiseG *int64          `json:"fixed_rate_paise_g"`
	MarginType      *MarginType     `json:"margin_type"`
	MarginValue     *int64          `json:"margin_value"`
	GSTEnabled      *bool           `json:"gst_enabled"`
	GSTBps          *int64          `json:"gst_bps"`
	WeekendTrading  *bool           `json:"weekend_trading"`
}

func (h adminHandlers) save(c fiber.Ctx) error {
	var in saveBody
	if c.Bind().JSON(&in) != nil || len(in.BaseUpdatedAt) == 0 || in.Mode == nil || in.FixedRatePaiseG == nil ||
		in.MarginType == nil || in.MarginValue == nil || in.GSTEnabled == nil || in.GSTBps == nil || in.WeekendTrading == nil {
		return badBody(c)
	}
	var base *time.Time
	if json.Unmarshal(in.BaseUpdatedAt, &base) != nil {
		return badBody(c)
	}
	p, _ := auth.PrincipalFrom(c.Context())
	s, err := h.admin.Save(c.Context(), Actor{StaffID: p.StaffID, IP: c.IP()}, Metal(c.Params("metal")), base, Editable{
		Mode: *in.Mode, FixedRatePaiseG: *in.FixedRatePaiseG, MarginType: *in.MarginType, MarginValue: *in.MarginValue,
		GSTEnabled: *in.GSTEnabled, GSTBps: *in.GSTBps, WeekendTrading: *in.WeekendTrading})
	switch {
	case errors.Is(err, ErrBadMetal):
		return httpx.Error(c, fiber.StatusNotFound, "not_found", "not found")
	case errors.Is(err, ErrBadSettings):
		return httpx.Error(c, fiber.StatusBadRequest, "invalid_settings", err.Error())
	case errors.Is(err, ErrSettingsChanged):
		return httpx.Error(c, fiber.StatusConflict, "settings_changed", "the settings have changed, reload and try again")
	case err != nil:
		return h.internal(c, err)
	}
	return c.JSON(savedToJSON(s))
}
