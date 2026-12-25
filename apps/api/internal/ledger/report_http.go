package ledger

import (
	"bytes"
	"errors"
	"log/slog"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// AdminRoutes mounts the shop's reports for the owner and the accountant on the tenant scoped /v1 router.
//
//	GET /admin/metrics                              money movements today, this week, month and year
//	GET /admin/transactions/export?from=&to=        the same movements as CSV, IST days
//	POST /admin/transactions/:uuid/reverse          owner only: take back a wrong credit (Idempotency-Key, reason)
func AdminRoutes(r fiber.Router, rd Reader, a *auth.Service, log *slog.Logger) {
	now := rd.Now
	if now == nil {
		now = time.Now
	}
	signedIn, reader := a.RequireAuth(), a.RequireRole(auth.RoleOwner, auth.RoleAccountant)
	shopListRoutes(r, rd, log, signedIn, reader)
	r.Get("/admin/metrics", signedIn, reader, func(c fiber.Ctx) error {
		m, err := rd.Metrics(c.Context(), now())
		if err != nil {
			return txhttp.Internal(c, log, err)
		}
		c.Set(fiber.HeaderCacheControl, "no-store")
		return c.JSON(m)
	})
	r.Post("/admin/transactions/:uuid/reverse", signedIn, a.RequireRole(auth.RoleOwner), reverseHandler(rd.DB, now, log))
	r.Get("/admin/transactions/export", signedIn, reader, func(c fiber.Ctx) error {
		bad := func(msg string) error { return httpx.Error(c, fiber.StatusBadRequest, "bad_request", msg) }
		from, err1 := time.ParseInLocation(time.DateOnly, c.Query("from"), ist)
		to, err2 := time.ParseInLocation(time.DateOnly, c.Query("to"), ist)
		if err1 != nil || err2 != nil {
			return bad("from and to must be dates, YYYY-MM-DD")
		}
		if to.Before(from) || !to.Before(from.AddDate(0, 0, MaxExportDays)) {
			return bad("to must be from or later, at most 366 days in all")
		}
		p, _ := auth.PrincipalFrom(c.Context())
		var buf bytes.Buffer
		err := rd.Export(c.Context(), &buf, p, from, to, c.IP(), now())
		if errors.Is(err, ErrExportTooLarge) {
			return httpx.Error(c, fiber.StatusBadRequest, "too_many_rows", "choose a shorter range")
		}
		if err != nil {
			return txhttp.Internal(c, log, err)
		}
		c.Set(fiber.HeaderCacheControl, "no-store")
		c.Set(fiber.HeaderContentType, "text/csv; charset=utf-8")
		c.Set(fiber.HeaderContentDisposition,
			`attachment; filename="transactions-`+from.Format(time.DateOnly)+`-`+to.Format(time.DateOnly)+`.csv"`)
		return c.Send(buf.Bytes())
	})
}
