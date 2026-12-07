package vendorapp

import (
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"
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

// Routes lists every route of the panel, all under /operator.
func (o *Operator) Routes() []Route {
	return []Route{
		{"GET /operator", o.auth(http.HandlerFunc(o.panel))},
		{"GET /operator/api/tenants", o.auth(o.read(o.tenants))},
		{"GET /operator/api/rates", o.auth(o.read(o.rates))},
		{"POST /operator/api/rates", o.auth(o.write(o.publish))},
		{"GET /operator/api/tenants/{t}/clients", o.auth(o.read(o.clients))},
		{"POST /operator/api/tenants/{t}/clients", o.auth(o.write(o.newClient))},
		{"POST /operator/api/tenants/{t}/clients/{c}/revoke", o.auth(o.write(o.revoke))},
		{"GET /operator/api/tenants/{t}/orders", o.auth(o.read(o.orders))},
		{"GET /operator/api/tenants/{t}/settlements", o.auth(o.read(o.settlements))},
		{"POST /operator/api/tenants/{t}/settlements", o.auth(o.write(o.settle))},
	}
}

// Handler returns the routes.
func (o *Operator) Handler() http.Handler {
	mux := http.NewServeMux()
	for _, r := range o.Routes() {
		mux.Handle(r.Pattern, r.Handler)
	}
	return mux
}

func (o *Operator) auth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, p, ok := r.BasicAuth()
		// Hash both sides so the comparison time does not depend on the length of the guess.
		uh, ph := sha256.Sum256([]byte(u)), sha256.Sum256([]byte(p))
		wu, wp := sha256.Sum256([]byte(o.User)), sha256.Sum256([]byte(o.Password))
		good := subtle.ConstantTimeCompare(uh[:], wu[:]) & subtle.ConstantTimeCompare(ph[:], wp[:])
		if !ok || good != 1 || o.Password == "" {
			w.Header().Set("WWW-Authenticate", `Basic realm="vendor operator", charset="UTF-8"`)
			writeErr(w, http.StatusUnauthorized, "unauthorized", "operator login required")
			return
		}
		next.ServeHTTP(w, r)
	})
}

func (o *Operator) panel(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; connect-src 'self'; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
	_, _ = w.Write(panelHTML)
}

// opHandler gets the tenant already resolved from the {t} path value when the route has one.
type opHandler func(w http.ResponseWriter, r *http.Request, t Tenant)

func (o *Operator) read(h opHandler) http.Handler { return o.withTenant(h) }

// write adds the cross site guard: changes must be JSON and carry X-Operator-Request.
func (o *Operator) write(h opHandler) http.Handler {
	inner := o.withTenant(h)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Operator-Request") != "1" {
			writeErr(w, http.StatusForbidden, "forbidden", "missing X-Operator-Request header")
			return
		}
		inner.ServeHTTP(w, r)
	})
}

func (o *Operator) withTenant(h opHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var t Tenant
		if id := r.PathValue("t"); id != "" {
			var err error
			if t, err = o.Svc.TenantByUUID(r.Context(), id); err != nil {
				if errors.Is(err, ErrNotFound) {
					writeErr(w, http.StatusNotFound, "not_found", "unknown tenant")
					return
				}
				o.fail(w, r, err)
				return
			}
		}
		h(w, r, t)
	})
}

func (o *Operator) fail(w http.ResponseWriter, r *http.Request, err error) {
	if domainErr(w, err) {
		return
	}
	if o.Log != nil {
		o.Log.Error("operator request failed", "path", r.URL.Path, "err", err)
	}
	writeErr(w, http.StatusInternalServerError, "internal", "internal error")
}

func (o *Operator) tenants(w http.ResponseWriter, r *http.Request, _ Tenant) {
	list, err := o.Svc.Tenants(r.Context())
	if err != nil {
		o.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"tenants": list})
}

func (o *Operator) rates(w http.ResponseWriter, r *http.Request, _ Tenant) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	out := map[string]any{}
	for _, m := range []string{Gold, Silver} {
		list, err := o.Svc.RateHistory(r.Context(), m, time.Unix(0, 0), o.Svc.now().Add(time.Minute), limit)
		if err != nil {
			o.fail(w, r, err)
			return
		}
		out[m] = list
	}
	writeJSON(w, http.StatusOK, out)
}

type publishBody struct {
	Metal      string     `json:"metal"`
	RatePaiseG int64      `json:"rate_paise_g"`
	AsOf       *time.Time `json:"as_of"`
}

func (o *Operator) publish(w http.ResponseWriter, r *http.Request, _ Tenant) {
	var b publishBody
	if !o.body(w, r, &b) {
		return
	}
	rate, fwdErr, err := o.Svc.PublishRate(r.Context(), "operator", b.Metal, b.RatePaiseG, b.AsOf)
	if err != nil {
		o.fail(w, r, err)
		return
	}
	resp := map[string]any{"rate": rate, "forwarded": fwdErr == nil && o.Svc.Forwarder != nil}
	if fwdErr != nil {
		if o.Log != nil {
			o.Log.Warn("rate stored but not forwarded", "err", fwdErr)
		}
		resp["forward_error"] = "the rate service did not accept the rate"
	}
	writeJSON(w, http.StatusCreated, resp)
}

func (o *Operator) clients(w http.ResponseWriter, r *http.Request, t Tenant) {
	list, err := o.Svc.ListClients(r.Context(), t.ID)
	if err != nil {
		o.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"clients": list})
}

func (o *Operator) newClient(w http.ResponseWriter, r *http.Request, t Tenant) {
	var b struct {
		Label string `json:"label"`
	}
	if !o.body(w, r, &b) {
		return
	}
	c, err := o.Svc.CreateClient(r.Context(), "operator", t.ID, b.Label)
	if err != nil {
		o.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, c)
}

func (o *Operator) revoke(w http.ResponseWriter, r *http.Request, t Tenant) {
	c, err := o.Svc.RevokeClient(r.Context(), "operator", t.ID, r.PathValue("c"))
	if err != nil {
		o.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, c)
}

func (o *Operator) orders(w http.ResponseWriter, r *http.Request, t Tenant) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := o.Svc.ListOrders(r.Context(), t.ID, limit)
	if err != nil {
		o.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"orders": list})
}

func (o *Operator) settlements(w http.ResponseWriter, r *http.Request, t Tenant) {
	list, err := o.Svc.ListSettlements(r.Context(), t.ID, 100)
	if err != nil {
		o.fail(w, r, err)
		return
	}
	out := make([]Settlement, 0, len(list))
	for _, s := range list {
		full, err := o.Svc.GetSettlement(r.Context(), t.ID, s.UUID)
		if err != nil {
			o.fail(w, r, err)
			return
		}
		out = append(out, full)
	}
	writeJSON(w, http.StatusOK, map[string]any{"settlements": out})
}

func (o *Operator) settle(w http.ResponseWriter, r *http.Request, t Tenant) {
	var b struct {
		PeriodStart string `json:"period_start"`
		PeriodEnd   string `json:"period_end"`
	}
	if !o.body(w, r, &b) {
		return
	}
	st, created, err := o.Svc.GenerateSettlement(r.Context(), "operator", t.ID, b.PeriodStart, b.PeriodEnd)
	if err != nil {
		o.fail(w, r, err)
		return
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
	}
	writeJSON(w, status, st)
}

// body decodes a JSON request body of at most 4 KiB.
func (o *Operator) body(w http.ResponseWriter, r *http.Request, v any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 4<<10)
	buf, err := io.ReadAll(r.Body)
	if err == nil {
		err = decodeStrict(buf, v)
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, "bad_body", "invalid JSON body")
		return false
	}
	return true
}
