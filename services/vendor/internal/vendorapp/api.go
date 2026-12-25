package vendorapp

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
)

const maxBody = 16 << 10

// API is the signed, tenant facing HTTP surface. Every /v1 route requires a valid signature.
type API struct {
	Svc *Service
	// Window is how far a request timestamp may differ from the server clock, either way.
	Window time.Duration
	Log    *slog.Logger
	Pinger interface{ Ping(context.Context) error }
}

// Register mounts the routes on r.
func (a *API) Register(r fiber.Router) {
	r.Get("/healthz", func(c fiber.Ctx) error { return writeJSON(c, http.StatusOK, map[string]string{"status": "ok"}) })
	r.Get("/readyz", a.ready)
	r.Get("/v1/rates/latest", a.signed(a.latestRate))
	r.Get("/v1/rates/history", a.signed(a.rateHistory))
	r.Post("/v1/orders", a.signed(a.placeOrder))
	r.Get("/v1/orders", a.signed(a.listOrders))
	r.Get("/v1/orders/:id", a.signed(a.getOrder))
	r.Get("/v1/settlements", a.signed(a.listSettlements))
	r.Get("/v1/settlements/:id", a.signed(a.getSettlement))
}

func (a *API) ready(c fiber.Ctx) error {
	ctx, cancel := context.WithTimeout(c.Context(), 2*time.Second)
	defer cancel()
	if a.Pinger != nil {
		if err := a.Pinger.Ping(ctx); err != nil {
			return writeJSON(c, http.StatusServiceUnavailable, map[string]string{"status": "not_ready"})
		}
	}
	return writeJSON(c, http.StatusOK, map[string]string{"status": "ready"})
}

type signedHandler func(c fiber.Ctx, p Principal, body []byte) error

// signed checks the timestamp window and the signature, and only then runs h. The body is read once, so the
// signature covers exactly the bytes the handler decodes.
func (a *API) signed(h signedHandler) fiber.Handler {
	return func(c fiber.Ctx) error {
		body := c.Body()
		keyID := c.Get(HeaderKey)
		ts, terr := strconv.ParseInt(c.Get(HeaderTimestamp), 10, 64)
		sig := c.Get(HeaderSignature)
		if keyID == "" || sig == "" || terr != nil {
			return writeErr(c, http.StatusUnauthorized, "unauthorized", "missing or malformed signature headers")
		}
		skew := a.Svc.now().Sub(time.Unix(ts, 0))
		if skew < 0 {
			skew = -skew
		}
		if skew > a.Window {
			return writeErr(c, http.StatusUnauthorized, "timestamp_out_of_window", "request timestamp is outside the allowed window")
		}
		// The path as the client sent it, and the query with repeated keys kept, exactly what the client signed.
		escaped := string(c.Request().URI().PathOriginal())
		q, _ := url.ParseQuery(string(c.Request().URI().QueryString()))
		method := c.Method()
		p, err := a.Svc.Authenticate(c.Context(), keyID, func(secret string) bool {
			return Verify(secret, ts, method, escaped, q, body, sig)
		})
		switch {
		case err == nil:
		case errors.Is(err, ErrUnauthorized):
			return writeErr(c, http.StatusUnauthorized, "unauthorized", "invalid signature")
		case errors.Is(err, ErrTenantNotActive):
			return writeErr(c, http.StatusForbidden, "tenant_suspended", "the tenant is suspended")
		default:
			return failResponse(c, a.Log, err)
		}
		return h(c, p, body)
	}
}

func (a *API) latestRate(c fiber.Ctx, _ Principal, _ []byte) error {
	rate, err := a.Svc.LatestRate(c.Context(), c.Query("metal"))
	if err != nil {
		return failResponse(c, a.Log, err)
	}
	return writeJSON(c, http.StatusOK, rate)
}

func (a *API) rateHistory(c fiber.Ctx, _ Principal, _ []byte) error {
	from, to := time.Unix(0, 0), a.Svc.now().Add(time.Minute)
	var err error
	if v := c.Query("from"); v != "" {
		if from, err = time.Parse(time.RFC3339, v); err != nil {
			return writeErr(c, http.StatusBadRequest, "bad_time", "from must be RFC 3339")
		}
	}
	if v := c.Query("to"); v != "" {
		if to, err = time.Parse(time.RFC3339, v); err != nil {
			return writeErr(c, http.StatusBadRequest, "bad_time", "to must be RFC 3339")
		}
	}
	limit, _ := strconv.Atoi(c.Query("limit"))
	rates, err := a.Svc.RateHistory(c.Context(), c.Query("metal"), from, to, limit)
	if err != nil {
		return failResponse(c, a.Log, err)
	}
	return writeJSON(c, http.StatusOK, map[string]any{"rates": rates})
}

func (a *API) placeOrder(c fiber.Ctx, p Principal, body []byte) error {
	var req OrderRequest
	if err := decodeStrict(body, &req); err != nil {
		return writeErr(c, http.StatusBadRequest, "bad_body", "invalid JSON body")
	}
	o, replayed, err := a.Svc.PlaceOrder(c.Context(), p, c.Get("Idempotency-Key"), req)
	if err != nil {
		return failResponse(c, a.Log, err)
	}
	if replayed {
		c.Set("Idempotent-Replay", "true")
		return writeJSON(c, http.StatusOK, o)
	}
	return writeJSON(c, http.StatusCreated, o)
}

func (a *API) getOrder(c fiber.Ctx, p Principal, _ []byte) error {
	o, err := a.Svc.GetOrder(c.Context(), p.TenantID, c.Params("id"))
	if err != nil {
		return failResponse(c, a.Log, err)
	}
	return writeJSON(c, http.StatusOK, o)
}

func (a *API) listOrders(c fiber.Ctx, p Principal, _ []byte) error {
	limit, _ := strconv.Atoi(c.Query("limit"))
	orders, err := a.Svc.ListOrders(c.Context(), p.TenantID, limit)
	if err != nil {
		return failResponse(c, a.Log, err)
	}
	return writeJSON(c, http.StatusOK, map[string]any{"orders": orders})
}

func (a *API) listSettlements(c fiber.Ctx, p Principal, _ []byte) error {
	limit, _ := strconv.Atoi(c.Query("limit"))
	list, err := a.Svc.ListSettlements(c.Context(), p.TenantID, limit)
	if err != nil {
		return failResponse(c, a.Log, err)
	}
	return writeJSON(c, http.StatusOK, map[string]any{"settlements": list})
}

func (a *API) getSettlement(c fiber.Ctx, p Principal, _ []byte) error {
	st, err := a.Svc.GetSettlement(c.Context(), p.TenantID, c.Params("id"))
	if err != nil {
		return failResponse(c, a.Log, err)
	}
	return writeJSON(c, http.StatusOK, st)
}
