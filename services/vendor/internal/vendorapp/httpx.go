package vendorapp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"
)

type apiError struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

func writeJSON(c fiber.Ctx, status int, v any) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.Status(status).JSON(v)
}

func writeErr(c fiber.Ctx, status int, code, msg string) error {
	var e apiError
	e.Error.Code, e.Error.Message = code, msg
	return writeJSON(c, status, e)
}

// NewApp builds the Fiber application with the signed API and, when op is not nil, the operator panel.
func NewApp(a *API, op *Operator, log *slog.Logger) *fiber.App {
	app := fiber.New(fiber.Config{
		BodyLimit:    maxBody,
		ErrorHandler: errorHandler(log),
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  60 * time.Second,
	})
	a.Register(app)
	if op != nil {
		op.Register(app)
	}
	return app
}

// errorHandler turns router level errors (unknown route, body too large) into the standard envelope.
func errorHandler(log *slog.Logger) fiber.ErrorHandler {
	return func(c fiber.Ctx, err error) error {
		var fe *fiber.Error
		if errors.As(err, &fe) {
			code := map[int]string{
				http.StatusNotFound: "not_found", http.StatusMethodNotAllowed: "method_not_allowed",
				http.StatusRequestEntityTooLarge: "body_too_large",
			}[fe.Code]
			if code == "" {
				code = "http_error"
			}
			return writeErr(c, fe.Code, code, fe.Message)
		}
		return failResponse(c, log, err)
	}
}

// domainErr writes the response for a rule violation. It reports false for anything else.
func domainErr(c fiber.Ctx, err error) bool {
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
			_ = writeErr(c, t.m.status, t.m.code, err.Error())
			return true
		}
	}
	return false
}

// writeJump answers a refused jump with both rates, so the operator can be asked to confirm.
func writeJump(c fiber.Ctx, e *RateJumpError) error {
	return writeJSON(c, http.StatusConflict, map[string]any{"error": map[string]any{
		"code": "rate_jump", "message": e.Error(), "metal": e.Metal,
		"last_rate_paise_g": e.LastPaiseG, "rate_paise_g": e.RatePaiseG, "limit_bp": e.LimitBP,
	}})
}

// failResponse answers any error: a rule violation by its code, a cancelled or expired request as 503, and
// everything else as an opaque 500. The error text of a 500 never reaches the client. It is shared by the
// signed API and the operator panel, so both answer the same way.
func failResponse(c fiber.Ctx, log *slog.Logger, err error) error {
	var jump *RateJumpError
	switch {
	case errors.As(err, &jump):
		return writeJump(c, jump)
	case domainErr(c, err):
		return nil
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return writeErr(c, http.StatusServiceUnavailable, "unavailable", "request was cancelled")
	}
	if log != nil {
		log.Error("request failed", "path", c.Path(), "err", err)
	}
	return writeErr(c, http.StatusInternalServerError, "internal", "internal error")
}

// decodeStrict decodes exactly one JSON value, rejecting unknown fields and anything after the value.
func decodeStrict(b []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	// A second Decode must find the end of the input. More() cannot tell: it is false after a top level object.
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return errors.New("trailing data")
	}
	return nil
}
