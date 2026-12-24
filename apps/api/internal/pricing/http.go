package pricing

import (
	"errors"
	"log/slog"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
)

// CustomerFunc returns the public uuid of the signed in customer, or false when the request has none.
type CustomerFunc func(c fiber.Ctx) (uuid string, ok bool)

// Routes registers the pricing endpoints on a tenant scoped router.
//
//	GET  /rates         display prices, no sign in needed
//	POST /quotes        lock a price for the signed in customer
//	GET  /quotes/:uuid  read one of their quotes
//
// The quote routes are registered only when customer is set, so an API with no sign in yet exposes none.
func Routes(r fiber.Router, svc *Service, customer CustomerFunc, log *slog.Logger) {
	h := handlers{svc: svc, customer: customer, log: log}
	r.Get("/rates", h.rates)
	if customer != nil {
		r.Post("/quotes", h.createQuote)
		r.Get("/quotes/:uuid", h.getQuote)
	}
}

// AdminRoutes mounts the pricing settings for the shop owner, on the same tenant scoped router.
//
//	GET /admin/pricing          the settings of every configured metal
//	PUT /admin/pricing/:metal   save one metal's settings
func AdminRoutes(r fiber.Router, a *Admin, authSvc *auth.Service, log *slog.Logger) {
	h := adminHandlers{admin: a, log: log}
	signedIn, owner := authSvc.RequireAuth(), authSvc.RequireRole(auth.RoleOwner)
	r.Get("/admin/pricing", signedIn, owner, h.list)
	r.Put("/admin/pricing/:metal", signedIn, owner, h.save)
}

type handlers struct {
	svc      *Service
	customer CustomerFunc
	log      *slog.Logger
}

type priceJSON struct {
	Metal           Metal  `json:"metal"`
	Available       bool   `json:"available"`
	Reason          string `json:"reason,omitempty"`
	Mode            Mode   `json:"mode,omitempty"`
	BaseRatePaiseG  int64  `json:"base_rate_paise_g,omitempty"`
	MarginPaiseG    int64  `json:"margin_paise_g,omitempty"`
	GSTPaiseG       int64  `json:"gst_paise_g,omitempty"`
	FinalRatePaiseG int64  `json:"final_rate_paise_g,omitempty"`
}

func (h handlers) rates(c fiber.Ctx) error {
	prices, err := h.svc.Prices(c.Context())
	if err != nil {
		return h.fail(c, err)
	}
	out := make([]priceJSON, 0, len(prices))
	for _, p := range prices {
		j := priceJSON{Metal: p.Metal}
		if p.Err != nil {
			j.Reason = reasonCode(p.Err)
		} else {
			j.Available, j.Mode = true, p.Breakdown.Mode
			j.BaseRatePaiseG, j.MarginPaiseG = p.Breakdown.BaseRatePaiseG, p.Breakdown.MarginPaiseG
			j.GSTPaiseG, j.FinalRatePaiseG = p.Breakdown.GSTPaiseG, p.Breakdown.FinalRatePaiseG
		}
		out = append(out, j)
	}
	return c.JSON(fiber.Map{"rates": out})
}

type quoteBody struct {
	Metal       Metal `json:"metal"`
	AmountPaise int64 `json:"amount_paise"`
	QuantityMg  int64 `json:"quantity_mg"`
}

type quoteJSON struct {
	UUID            string    `json:"uuid"`
	Metal           Metal     `json:"metal"`
	Mode            Mode      `json:"mode"`
	BaseRatePaiseG  int64     `json:"base_rate_paise_g"`
	MarginPaiseG    int64     `json:"margin_paise_g"`
	GSTPaiseG       int64     `json:"gst_paise_g"`
	FinalRatePaiseG int64     `json:"final_rate_paise_g"`
	GSTBps          int64     `json:"gst_bps"`
	AmountPaise     int64     `json:"amount_paise"`
	QuantityMg      int64     `json:"quantity_mg"`
	CreatedAt       time.Time `json:"created_at"`
	ExpiresAt       time.Time `json:"expires_at"`
	Expired         bool      `json:"expired"`
}

func (h handlers) toJSON(q Quote) quoteJSON {
	return quoteJSON{
		UUID: q.UUID, Metal: q.Metal, Mode: q.Breakdown.Mode, BaseRatePaiseG: q.Breakdown.BaseRatePaiseG,
		MarginPaiseG: q.Breakdown.MarginPaiseG, GSTPaiseG: q.Breakdown.GSTPaiseG, FinalRatePaiseG: q.Breakdown.FinalRatePaiseG,
		GSTBps: q.GSTBps, AmountPaise: q.AmountPaise, QuantityMg: q.QuantityMg,
		CreatedAt: q.CreatedAt, ExpiresAt: q.ExpiresAt, Expired: q.Expired(h.svc.now()),
	}
}

func (h handlers) createQuote(c fiber.Ctx) error {
	cust, ok := h.customer(c)
	if !ok {
		return httpx.Error(c, fiber.StatusUnauthorized, "unauthorized", "sign in first")
	}
	var b quoteBody
	if err := c.Bind().JSON(&b); err != nil {
		return httpx.Error(c, fiber.StatusBadRequest, "bad_body", "amount_paise and quantity_mg must be whole numbers")
	}
	q, err := h.svc.CreateQuote(c.Context(), QuoteRequest{CustomerUUID: cust, Metal: b.Metal, AmountPaise: b.AmountPaise, QuantityMg: b.QuantityMg})
	if err != nil {
		return h.fail(c, err)
	}
	return c.Status(fiber.StatusCreated).JSON(h.toJSON(q))
}

func (h handlers) getQuote(c fiber.Ctx) error {
	cust, ok := h.customer(c)
	if !ok {
		return httpx.Error(c, fiber.StatusUnauthorized, "unauthorized", "sign in first")
	}
	q, err := h.svc.GetQuote(c.Context(), cust, c.Params("uuid"))
	if errors.Is(err, ErrQuoteExpired) {
		return c.Status(fiber.StatusGone).JSON(h.toJSON(q))
	}
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(h.toJSON(q))
}

func reasonCode(err error) string {
	switch {
	case errors.Is(err, ErrMarketClosed):
		return "market_closed"
	case errors.Is(err, ErrStaleRate):
		return "stale_rate"
	case errors.Is(err, ErrRatesUnavailable):
		return "rates_unavailable"
	case errors.Is(err, ErrBelowMinimum):
		return "below_minimum"
	case errors.Is(err, ErrKYCRequired):
		return "kyc_required"
	case errors.Is(err, ErrOverLimit):
		return "over_limit"
	case errors.Is(err, ErrOverOrderLimit):
		return "over_order_limit"
	case errors.Is(err, ErrTooSmall):
		return "too_small"
	case errors.Is(err, ErrTooLarge):
		return "too_large"
	case errors.Is(err, ErrBadMetal):
		return "bad_metal"
	case errors.Is(err, ErrBadRequest):
		return "bad_request"
	case errors.Is(err, ErrNoSettings):
		return "not_configured"
	case errors.Is(err, ErrQuoteNotFound):
		return "quote_not_found"
	case errors.Is(err, ErrCustomerNotFound):
		return "customer_not_found"
	}
	return "unavailable"
}

func (h handlers) fail(c fiber.Ctx, err error) error {
	code := reasonCode(err)
	switch {
	case errors.Is(err, ErrQuoteNotFound), errors.Is(err, ErrCustomerNotFound), errors.Is(err, ErrNoSettings):
		return httpx.Error(c, fiber.StatusNotFound, code, err.Error())
	case errors.Is(err, ErrBadMetal), errors.Is(err, ErrBadRequest), errors.Is(err, ErrTooLarge):
		return httpx.Error(c, fiber.StatusBadRequest, code, err.Error())
	case errors.Is(err, ErrMarketClosed), errors.Is(err, ErrStaleRate), errors.Is(err, ErrRatesUnavailable):
		return httpx.Error(c, fiber.StatusServiceUnavailable, code, "prices are paused right now")
	case IsClientError(err):
		return httpx.Error(c, fiber.StatusUnprocessableEntity, code, err.Error())
	}
	h.log.ErrorContext(c.Context(), "pricing failed", "error", err, "path", c.Path())
	return httpx.Error(c, fiber.StatusInternalServerError, "internal", "internal error")
}
