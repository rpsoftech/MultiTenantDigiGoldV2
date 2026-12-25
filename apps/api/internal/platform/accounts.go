package platform

// The platform users' own passwords, the platform audit list and what a shop's acting page needs to know.

import (
	"errors"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// errPasswordChange keeps an account with a reset password from everything but changing it.
var errPasswordChange = errors.New("platform: the password has to be changed")

// shopPanel names the platform's own domain: the acting page of a shop takes a token from that origin only.
func (s *Service) shopPanel(c fiber.Ctx) error {
	return c.JSON(fiber.Map{"platform_domain": s.Domains.PlatformDomain})
}

func (s *Service) changePassword(c fiber.Ctx) error {
	var in struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if c.Bind().JSON(&in) != nil || in.CurrentPassword == "" || in.NewPassword == "" {
		return txhttp.BadBody(c)
	}
	if err := s.Auth.ChangePlatformPassword(c.Context(), adminFrom(c), in.CurrentPassword, in.NewPassword, meta(c)); err != nil {
		return s.fail(c, err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (s *Service) resetPassword(c fiber.Ctx) error {
	temporary, err := s.Auth.ResetPlatformPassword(c.Context(), adminFrom(c), c.Params("uuid"), meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	noStore(c)
	return c.JSON(fiber.Map{"temporary_password": temporary})
}

type trailShop struct {
	UUID string `json:"uuid"`
	Name string `json:"name"`
}

type trailJSON struct {
	At      time.Time      `json:"at"`
	Action  string         `json:"action"`
	Actor   string         `json:"actor,omitempty"`
	Account string         `json:"account,omitempty"`
	Shop    *trailShop     `json:"shop,omitempty"`
	Detail  map[string]any `json:"detail,omitempty"`
}

func (s *Service) auditTrail(c fiber.Ctx) error {
	limit := defaultPage
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return badPage(c)
		}
		limit = min(n, maxPage)
	}
	rows, next, err := s.Auth.PlatformTrail(c.Context(), c.Query("after"), limit)
	if err != nil {
		return s.fail(c, err)
	}
	ids := make([]int64, 0, len(rows))
	for _, r := range rows {
		if r.TenantID > 0 {
			ids = append(ids, r.TenantID)
		}
	}
	shops, err := s.Tenants.Names(c.Context(), ids)
	if err != nil {
		return s.fail(c, err)
	}
	items := make([]trailJSON, 0, len(rows))
	for _, r := range rows {
		item := trailJSON{At: r.At, Action: r.Action, Actor: r.Actor, Account: r.Account, Detail: r.Detail}
		if t, ok := shops[r.TenantID]; ok {
			item.Shop = &trailShop{UUID: t.UUID, Name: t.Name}
		}
		items = append(items, item)
	}
	out := fiber.Map{"items": items}
	if next != "" {
		out["next"] = next
	}
	return c.JSON(out)
}
