package vendorapp

import (
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
)

//go:embed panel.html
var panelHTML []byte

// Operator is the small panel the vendor's staff use: publish rates, issue credentials, look at orders and
// close settlement periods. It is protected by one shared login (HTTP basic) and, for every change, a custom
// request header that a cross site form cannot send.
type Operator struct {
	Svc      *Service
	User     string
	Password string
	Log      *slog.Logger
}

// Register mounts the routes on r, all under /operator.
func (o *Operator) Register(r fiber.Router) {
	g := r.Group("/operator", o.auth)
	g.Get("", o.panel)
	g.Get("/api/tenants", o.read(o.tenants))
	g.Get("/api/rates", o.read(o.rates))
	g.Post("/api/rates", o.write(o.publish))
	g.Get("/api/tenants/:t/clients", o.read(o.clients))
	g.Post("/api/tenants/:t/clients", o.write(o.newClient))
	g.Post("/api/tenants/:t/clients/:c/revoke", o.write(o.revoke))
	g.Get("/api/tenants/:t/orders", o.read(o.orders))
	g.Get("/api/tenants/:t/settlements", o.read(o.settlements))
	g.Post("/api/tenants/:t/settlements", o.write(o.settle))
}

// basicCreds reads an Authorization header of the form "Basic base64(user:password)".
func basicCreds(h string) (user, pass string, ok bool) {
	b64, found := strings.CutPrefix(h, "Basic ")
	if !found {
		return "", "", false
	}
	raw, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return "", "", false
	}
	return strings.Cut(string(raw), ":")
}

func (o *Operator) auth(c fiber.Ctx) error {
	u, p, ok := basicCreds(c.Get(fiber.HeaderAuthorization))
	// Hash both sides so the comparison time does not depend on the length of the guess.
	uh, ph := sha256.Sum256([]byte(u)), sha256.Sum256([]byte(p))
	wu, wp := sha256.Sum256([]byte(o.User)), sha256.Sum256([]byte(o.Password))
	good := subtle.ConstantTimeCompare(uh[:], wu[:]) & subtle.ConstantTimeCompare(ph[:], wp[:])
	if !ok || good != 1 || o.Password == "" {
		c.Set(fiber.HeaderWWWAuthenticate, `Basic realm="vendor operator", charset="UTF-8"`)
		return writeErr(c, http.StatusUnauthorized, "unauthorized", "operator login required")
	}
	return c.Next()
}

func (o *Operator) panel(c fiber.Ctx) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	c.Set(fiber.HeaderContentSecurityPolicy, "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	c.Set(fiber.HeaderContentType, "text/html; charset=utf-8")
	return c.Send(panelHTML)
}

// opHandler gets the tenant already resolved from the :t path value when the route has one.
type opHandler func(c fiber.Ctx, t Tenant) error

func (o *Operator) read(h opHandler) fiber.Handler { return o.withTenant(h) }

// write adds the cross site guard: changes must carry X-Operator-Request, which a plain form cannot send.
func (o *Operator) write(h opHandler) fiber.Handler {
	inner := o.withTenant(h)
	return func(c fiber.Ctx) error {
		if c.Get("X-Operator-Request") != "1" {
			return writeErr(c, http.StatusForbidden, "forbidden", "missing X-Operator-Request header")
		}
		return inner(c)
	}
}

func (o *Operator) withTenant(h opHandler) fiber.Handler {
	return func(c fiber.Ctx) error {
		var t Tenant
		if id := c.Params("t"); id != "" {
			var err error
			if t, err = o.Svc.TenantByUUID(c.Context(), id); err != nil {
				return failResponse(c, o.Log, err)
			}
		}
		return h(c, t)
	}
}

func (o *Operator) tenants(c fiber.Ctx, _ Tenant) error {
	list, err := o.Svc.Tenants(c.Context())
	if err != nil {
		return failResponse(c, o.Log, err)
	}
	return writeJSON(c, http.StatusOK, map[string]any{"tenants": list})
}

func (o *Operator) rates(c fiber.Ctx, _ Tenant) error {
	limit, _ := strconv.Atoi(c.Query("limit"))
	out := map[string]any{}
	for _, m := range []string{Gold, Silver} {
		list, err := o.Svc.RateHistory(c.Context(), m, time.Unix(0, 0), o.Svc.now().Add(time.Minute), limit)
		if err != nil {
			return failResponse(c, o.Log, err)
		}
		out[m] = list
	}
	return writeJSON(c, http.StatusOK, out)
}

type publishBody struct {
	Metal      string     `json:"metal"`
	RatePaiseG int64      `json:"rate_paise_g"`
	AsOf       *time.Time `json:"as_of"`
	// Confirm accepts a rate too far from the last one, after the operator was shown both.
	Confirm bool `json:"confirm"`
}

func (o *Operator) publish(c fiber.Ctx, _ Tenant) error {
	var b publishBody
	if !o.body(c, &b) {
		return nil
	}
	publish := o.Svc.PublishRate
	if b.Confirm {
		publish = o.Svc.PublishConfirmedRate
	}
	rate, fwdErr, err := publish(c.Context(), "operator", b.Metal, b.RatePaiseG, b.AsOf)
	if err != nil {
		return failResponse(c, o.Log, err)
	}
	resp := map[string]any{"rate": rate, "forwarded": fwdErr == nil && o.Svc.Forwarder != nil}
	if fwdErr != nil {
		if o.Log != nil {
			o.Log.Warn("rate stored but not forwarded", "err", fwdErr)
		}
		resp["forward_error"] = "the rate service did not accept the rate"
	}
	return writeJSON(c, http.StatusCreated, resp)
}

func (o *Operator) clients(c fiber.Ctx, t Tenant) error {
	list, err := o.Svc.ListClients(c.Context(), t.ID)
	if err != nil {
		return failResponse(c, o.Log, err)
	}
	return writeJSON(c, http.StatusOK, map[string]any{"clients": list})
}

func (o *Operator) newClient(c fiber.Ctx, t Tenant) error {
	var b struct {
		Label string `json:"label"`
	}
	if !o.body(c, &b) {
		return nil
	}
	nc, err := o.Svc.CreateClient(c.Context(), "operator", t.ID, b.Label)
	if err != nil {
		return failResponse(c, o.Log, err)
	}
	return writeJSON(c, http.StatusCreated, nc)
}

func (o *Operator) revoke(c fiber.Ctx, t Tenant) error {
	cl, err := o.Svc.RevokeClient(c.Context(), "operator", t.ID, c.Params("c"))
	if err != nil {
		return failResponse(c, o.Log, err)
	}
	return writeJSON(c, http.StatusOK, cl)
}

func (o *Operator) orders(c fiber.Ctx, t Tenant) error {
	limit, _ := strconv.Atoi(c.Query("limit"))
	list, err := o.Svc.ListOrders(c.Context(), t.ID, limit)
	if err != nil {
		return failResponse(c, o.Log, err)
	}
	return writeJSON(c, http.StatusOK, map[string]any{"orders": list})
}

func (o *Operator) settlements(c fiber.Ctx, t Tenant) error {
	list, err := o.Svc.ListSettlementsWithLines(c.Context(), t.ID, 100)
	if err != nil {
		return failResponse(c, o.Log, err)
	}
	return writeJSON(c, http.StatusOK, map[string]any{"settlements": list})
}

func (o *Operator) settle(c fiber.Ctx, t Tenant) error {
	var b struct {
		PeriodStart string `json:"period_start"`
		PeriodEnd   string `json:"period_end"`
	}
	if !o.body(c, &b) {
		return nil
	}
	st, created, err := o.Svc.GenerateSettlement(c.Context(), "operator", t.ID, b.PeriodStart, b.PeriodEnd)
	if err != nil {
		return failResponse(c, o.Log, err)
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	return writeJSON(c, status, st)
}

const maxOperatorBody = 4 << 10

// body decodes a JSON request body of at most 4 KiB. On failure it has already answered and returns false.
func (o *Operator) body(c fiber.Ctx, v any) bool {
	b := c.Body()
	if len(b) > maxOperatorBody || decodeStrict(b, v) != nil {
		_ = writeErr(c, http.StatusBadRequest, "bad_body", "invalid JSON body")
		return false
	}
	return true
}
