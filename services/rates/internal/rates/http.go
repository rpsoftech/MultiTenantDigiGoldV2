package rates

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"net/http"
	"time"
)

// Pinger reports whether a dependency answers.
type Pinger interface {
	Ping(ctx context.Context) error
}

// HTTP builds the service handler: health checks, the vendor ingest endpoint and Socket.IO.
type HTTP struct {
	Ingestor    *Ingestor
	Hub         *Hub
	IngestToken string // shared secret for POST /internal/rates. Empty disables ingestion over HTTP.
	Redis       Pinger
}

// Handler returns the routes.
func (h HTTP) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", h.ready)
	if h.IngestToken != "" {
		mux.HandleFunc("POST /internal/rates", h.ingest)
	}
	if h.Hub != nil {
		mux.Handle("/socket.io/", h.Hub.Handler())
		mux.HandleFunc("GET /ratesz", h.rateStatus)
	}
	return mux
}

func (h HTTP) ready(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	if h.Redis != nil {
		if err := h.Redis.Ping(ctx); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "not_ready", "redis": "down"})
			return
		}
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
}

// rateStatus is what the monitor asks (docs/monitoring.md). It answers 200 whether the rates are fresh or not: a
// quiet feed is no reason to restart or take out this service.
func (h HTTP) rateStatus(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	stale, err := h.Hub.StaleMetals(ctx)
	switch {
	case err != nil:
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"status": "unknown"})
	case len(stale) > 0:
		writeJSON(w, http.StatusOK, map[string]any{"status": "stale", "metals": stale})
	default:
		writeJSON(w, http.StatusOK, map[string]string{"status": "fresh"})
	}
}

type ingestBody struct {
	Metal      Metal      `json:"metal"`
	RatePaiseG int64      `json:"rate_paise_g"`
	AsOf       *time.Time `json:"as_of"`
}

func (h HTTP) ingest(w http.ResponseWriter, r *http.Request) {
	got := r.Header.Get("X-Internal-Token")
	if subtle.ConstantTimeCompare([]byte(got), []byte(h.IngestToken)) != 1 {
		http.NotFound(w, r)
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 4096)
	var b ingestBody
	if err := json.NewDecoder(r.Body).Decode(&b); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_body", "invalid JSON")
		return
	}
	rate := Rate{Metal: b.Metal, RatePaiseG: b.RatePaiseG}
	if b.AsOf != nil {
		rate.AsOf = *b.AsOf
	}
	switch err := h.Ingestor.Ingest(r.Context(), rate); {
	case err == nil:
		writeJSON(w, http.StatusAccepted, map[string]string{"status": "accepted"})
	case errors.Is(err, ErrOlder):
		writeErr(w, http.StatusConflict, "older_rate", "a newer rate is already stored")
	case errors.Is(err, ErrBadMetal), errors.Is(err, ErrBadRate), errors.Is(err, ErrBadTime):
		writeErr(w, http.StatusUnprocessableEntity, "invalid_rate", err.Error())
	default:
		writeErr(w, http.StatusInternalServerError, "internal", "internal error")
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": msg}})
}
