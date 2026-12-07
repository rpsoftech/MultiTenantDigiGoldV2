package vendorapp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"time"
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

// Route is one registered pattern, "METHOD /path". The OpenAPI test compares this list with the spec.
type Route struct {
	Pattern string
	Handler http.Handler
}

// Routes lists every route the signed API serves.
func (a *API) Routes() []Route {
	return []Route{
		{"GET /healthz", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
		})},
		{"GET /readyz", http.HandlerFunc(a.ready)},
		{"GET /v1/rates/latest", a.signed(a.latestRate)},
		{"GET /v1/rates/history", a.signed(a.rateHistory)},
		{"POST /v1/orders", a.signed(a.placeOrder)},
		{"GET /v1/orders", a.signed(a.listOrders)},
		{"GET /v1/orders/{id}", a.signed(a.getOrder)},
		{"GET /v1/settlements", a.signed(a.listSettlements)},
		{"GET /v1/settlements/{id}", a.signed(a.getSettlement)},
	}
}

// Handler returns the routes.
func (a *API) Handler() http.Handler {
	mux := http.NewServeMux()
	for _, r := range a.Routes() {
		mux.Handle(r.Pattern, r.Handler)
	}
	return mux
}

func (a *API) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if a.Pinger != nil {
		if err := a.Pinger.Ping(ctx); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not_ready"})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

type signedHandler func(w http.ResponseWriter, r *http.Request, p Principal, body []byte)

// signed reads the body, checks the timestamp window and the signature, and only then runs h.
func (a *API) signed(h signedHandler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			writeErr(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body is too large")
			return
		}
		keyID := r.Header.Get(HeaderKey)
		ts, terr := strconv.ParseInt(r.Header.Get(HeaderTimestamp), 10, 64)
		sig := r.Header.Get(HeaderSignature)
		if keyID == "" || sig == "" || terr != nil {
			writeErr(w, http.StatusUnauthorized, "unauthorized", "missing or malformed signature headers")
			return
		}
		skew := a.Svc.now().Sub(time.Unix(ts, 0))
		if skew < 0 {
			skew = -skew
		}
		if skew > a.Window {
			writeErr(w, http.StatusUnauthorized, "timestamp_out_of_window", "request timestamp is outside the allowed window")
			return
		}
		escaped, q := r.URL.EscapedPath(), r.URL.Query()
		p, err := a.Svc.Authenticate(r.Context(), keyID, func(secret string) bool {
			return Verify(secret, ts, r.Method, escaped, q, body, sig)
		})
		switch {
		case err == nil:
		case errors.Is(err, ErrUnauthorized):
			writeErr(w, http.StatusUnauthorized, "unauthorized", "invalid signature")
			return
		case errors.Is(err, ErrTenantNotActive):
			writeErr(w, http.StatusForbidden, "tenant_suspended", "the tenant is suspended")
			return
		default:
			a.fail(w, r, err)
			return
		}
		h(w, r, p, body)
	})
}

func (a *API) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		writeErr(w, http.StatusServiceUnavailable, "unavailable", "request was cancelled")
	default:
		if a.Log != nil {
			a.Log.Error("request failed", "path", r.URL.Path, "err", err)
		}
		writeErr(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

// domainErr maps rule violations to responses. It reports false for anything else.
func domainErr(w http.ResponseWriter, err error) bool {
	type m struct {
		status int
		code   string
	}
	table := []struct {
		err error
		m   m
	}{
		{ErrBadMetal, m{400, "bad_metal"}}, {ErrBadRate, m{400, "bad_rate"}}, {ErrBadTime, m{400, "bad_time"}},
		{ErrBadQuantity, m{400, "bad_quantity"}}, {ErrBadReference, m{400, "bad_reference"}},
		{ErrBadIdemKey, m{400, "bad_idempotency_key"}}, {ErrBadPeriod, m{400, "bad_period"}},
		{ErrIdemKeyReuse, m{422, "idempotency_key_reuse"}}, {ErrOlderRate, m{409, "older_rate"}},
		{ErrNotFound, m{404, "not_found"}}, {ErrNoRate, m{503, "no_rate"}}, {ErrStaleRate, m{503, "stale_rate"}},
		{ErrTenantNotActive, m{403, "tenant_not_active"}},
	}
	for _, t := range table {
		if errors.Is(err, t.err) {
			writeErr(w, t.m.status, t.m.code, err.Error())
			return true
		}
	}
	return false
}

func (a *API) latestRate(w http.ResponseWriter, r *http.Request, _ Principal, _ []byte) {
	rate, err := a.Svc.LatestRate(r.Context(), r.URL.Query().Get("metal"))
	if err != nil {
		if !domainErr(w, err) {
			a.fail(w, r, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, rate)
}

func (a *API) rateHistory(w http.ResponseWriter, r *http.Request, _ Principal, _ []byte) {
	q := r.URL.Query()
	from, to := time.Unix(0, 0), a.Svc.now().Add(time.Minute)
	var err error
	if v := q.Get("from"); v != "" {
		if from, err = time.Parse(time.RFC3339, v); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_time", "from must be RFC 3339")
			return
		}
	}
	if v := q.Get("to"); v != "" {
		if to, err = time.Parse(time.RFC3339, v); err != nil {
			writeErr(w, http.StatusBadRequest, "bad_time", "to must be RFC 3339")
			return
		}
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	rates, err := a.Svc.RateHistory(r.Context(), q.Get("metal"), from, to, limit)
	if err != nil {
		if !domainErr(w, err) {
			a.fail(w, r, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"rates": rates})
}

func (a *API) placeOrder(w http.ResponseWriter, r *http.Request, p Principal, body []byte) {
	var req OrderRequest
	if err := decodeStrict(body, &req); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_body", "invalid JSON body")
		return
	}
	o, replayed, err := a.Svc.PlaceOrder(r.Context(), p, r.Header.Get("Idempotency-Key"), req)
	if err != nil {
		if !domainErr(w, err) {
			a.fail(w, r, err)
		}
		return
	}
	if replayed {
		w.Header().Set("Idempotent-Replay", "true")
		writeJSON(w, http.StatusOK, o)
		return
	}
	writeJSON(w, http.StatusCreated, o)
}

func (a *API) getOrder(w http.ResponseWriter, r *http.Request, p Principal, _ []byte) {
	o, err := a.Svc.GetOrder(r.Context(), p.TenantID, r.PathValue("id"))
	if err != nil {
		if !domainErr(w, err) {
			a.fail(w, r, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, o)
}

func (a *API) listOrders(w http.ResponseWriter, r *http.Request, p Principal, _ []byte) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	orders, err := a.Svc.ListOrders(r.Context(), p.TenantID, limit)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"orders": orders})
}

func (a *API) listSettlements(w http.ResponseWriter, r *http.Request, p Principal, _ []byte) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := a.Svc.ListSettlements(r.Context(), p.TenantID, limit)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"settlements": list})
}

func (a *API) getSettlement(w http.ResponseWriter, r *http.Request, p Principal, _ []byte) {
	st, err := a.Svc.GetSettlement(r.Context(), p.TenantID, r.PathValue("id"))
	if err != nil {
		if !domainErr(w, err) {
			a.fail(w, r, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// decodeStrict rejects unknown fields and trailing data.
func decodeStrict(b []byte, v any) error {
	dec := json.NewDecoder(bytesReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if dec.More() {
		return errors.New("trailing data")
	}
	return nil
}
