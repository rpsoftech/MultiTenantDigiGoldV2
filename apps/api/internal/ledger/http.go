package ledger

import (
	"log/slog"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Routes mounts the signed in customer's own wallet reads on the tenant scoped /v1 router.
//
//	GET /wallet/balance    gold and silver held, summed from the ledger
//	GET /wallet/passbook   the entries behind it, newest first (?limit=, ?before=<entry uuid>)
//
// The customer is the one of the session: no request names a customer.
func Routes(r fiber.Router, rd Reader, a *auth.Service, log *slog.Logger) {
	g := r.Group("/wallet", a.RequireAuth(), a.RequireCustomer())
	g.Get("/balance", func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c.Context())
		h, err := rd.Holdings(c.Context(), p.CustomerID)
		if err != nil {
			return txhttp.Internal(c, log, err)
		}
		c.Set(fiber.HeaderCacheControl, "no-store")
		return c.JSON(fiber.Map{"gold_mg": h.GoldMg, "silver_mg": h.SilverMg})
	})
	g.Get("/passbook", func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c.Context())
		limit := 0
		if s := c.Query("limit"); s != "" {
			n, err := strconv.Atoi(s)
			if err != nil || n < 1 || n > MaxPage {
				return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "limit must be from 1 to 200")
			}
			limit = n
		}
		before := c.Query("before")
		if before != "" && !txhttp.ValidUUID(before) {
			return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "before must be an entry uuid")
		}
		list, more, err := rd.Passbook(c.Context(), p.CustomerID, before, limit)
		if err != nil {
			return txhttp.Internal(c, log, err)
		}
		entries := make([]entryJSON, 0, len(list))
		for _, e := range list {
			entries = append(entries, entryJSON(e))
		}
		out := passbookJSON{Entries: entries}
		if more {
			out.NextBefore = entries[len(entries)-1].UUID
		}
		c.Set(fiber.HeaderCacheControl, "no-store")
		return c.JSON(out)
	})
}

type passbookJSON struct {
	Entries    []entryJSON `json:"entries"`
	NextBefore string      `json:"next_before,omitempty"`
}

type entryJSON struct {
	UUID        string    `json:"uuid"`
	Kind        string    `json:"kind"`
	Metal       string    `json:"metal"`
	QuantityMg  int64     `json:"quantity_mg"`
	AmountPaise int64     `json:"amount_paise"`
	CreatedAt   time.Time `json:"created_at"`

	TransactionUUID string `json:"transaction_uuid,omitempty"`
}
