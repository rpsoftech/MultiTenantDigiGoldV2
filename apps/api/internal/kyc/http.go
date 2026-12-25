package kyc

import (
	"errors"
	"log/slog"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Routes mounts the KYC endpoints on the tenant scoped /v1 router. All of them are for the signed in customer.
//
//	GET  /kyc                    KYC tier, masked values and the latest attempt
//	GET  /kyc/terms              the terms version to accept
//	POST /kyc/verifications      start a verification (Idempotency-Key required); the PAN is never stored
//	GET  /kyc/verifications/:uuid one attempt
func Routes(r fiber.Router, svc *Service, a *auth.Service) {
	h := handlers{svc: svc, log: svc.Log}
	g := r.Group("/kyc", a.RequireAuth(), a.RequireCustomer())
	g.Get("", h.status)
	g.Get("/terms", h.terms)
	g.Post("/verifications", h.start)
	g.Get("/verifications/:uuid", h.get)
}

type handlers struct {
	svc *Service
	log *slog.Logger
}

type verificationJSON struct {
	UUID         string     `json:"uuid"`
	Status       string     `json:"status"`
	Provider     string     `json:"provider"`
	PANMasked    string     `json:"pan_masked"`
	AadhaarLast4 string     `json:"aadhaar_last4,omitempty"`
	TermsVersion string     `json:"terms_version"`
	FailureCode  string     `json:"failure_code,omitempty"`
	CreatedAt    time.Time  `json:"created_at"`
	CompletedAt  *time.Time `json:"completed_at,omitempty"`
}

func toJSON(v Verification) verificationJSON {
	return verificationJSON{UUID: v.UUID, Status: v.Status, Provider: v.Provider, PANMasked: v.PANMasked, AadhaarLast4: v.AadhaarLast4,
		TermsVersion: v.TermsVersion, FailureCode: v.FailureCode, CreatedAt: v.CreatedAt, CompletedAt: v.CompletedAt}
}

func principal(c fiber.Ctx) auth.Principal {
	p, _ := auth.PrincipalFrom(c.Context())
	return p
}

func (h handlers) status(c fiber.Ctx) error {
	st, err := h.svc.Status(c.Context(), principal(c))
	if err != nil {
		return h.fail(c, err)
	}
	out := fiber.Map{"tier": st.Tier}
	if st.Provider != "" {
		out["provider"] = st.Provider
	}
	if st.PANMasked != "" {
		out["pan_masked"] = st.PANMasked
	}
	if st.AadhaarLast4 != "" {
		out["aadhaar_last4"] = st.AadhaarLast4
	}
	if st.VerifiedAt != nil {
		out["verified_at"] = st.VerifiedAt
	}
	if st.Latest != nil {
		out["latest"] = toJSON(*st.Latest)
	}
	return c.JSON(out)
}

func (h handlers) terms(c fiber.Ctx) error {
	t, err := h.svc.CurrentTerms(c.Context(), principal(c))
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(fiber.Map{"version": t.Version, "body_url": t.BodyURL})
}

func (h handlers) start(c fiber.Ctx) error {
	key, ok := txhttp.IdempotencyKey(c)
	if !ok {
		return txhttp.MissingKey(c)
	}
	var in struct {
		PAN          string `json:"pan"`
		TermsVersion string `json:"terms_version"`
		Consent      bool   `json:"consent"`
	}
	if c.Bind().JSON(&in) != nil {
		return txhttp.BadBody(c)
	}
	v, err := h.svc.Start(c.Context(), principal(c), StartInput{PAN: in.PAN, TermsVersion: in.TermsVersion, Consent: in.Consent, Key: key}, c.IP())
	if err != nil {
		return h.fail(c, err)
	}
	status := fiber.StatusCreated
	if v.Replayed {
		status = fiber.StatusOK
	}
	return c.Status(status).JSON(toJSON(v))
}

func (h handlers) get(c fiber.Ctx) error {
	v, err := h.svc.Get(c.Context(), principal(c), c.Params("uuid"))
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toJSON(v))
}

func (h handlers) fail(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return txhttp.NotFound(c)
	case errors.Is(err, ErrBadRequest):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrKeyConflict):
		return httpx.Error(c, fiber.StatusConflict, "idempotency_key_reused", "this Idempotency-Key was used for a different request")
	case errors.Is(err, ErrAlreadyVerified):
		return httpx.Error(c, fiber.StatusConflict, "already_verified", "your KYC is already complete")
	case errors.Is(err, ErrInProgress):
		return httpx.Error(c, fiber.StatusConflict, "in_progress", "a verification is already in progress, try again in a minute")
	case errors.Is(err, ErrProfileIncomplete):
		return httpx.Error(c, fiber.StatusConflict, "profile_incomplete", "add your name to your profile first")
	case errors.Is(err, ErrTooManyAttempts):
		return httpx.Error(c, fiber.StatusTooManyRequests, "too_many_attempts", "too many unsuccessful checks, try again tomorrow")
	case errors.Is(err, ErrNoTerms):
		return httpx.Error(c, fiber.StatusNotFound, "no_terms", "no terms have been published yet")
	case errors.Is(err, auth.ErrForbidden):
		return httpx.Error(c, fiber.StatusForbidden, "forbidden", "not allowed")
	}
	return txhttp.Internal(c, h.log, err)
}
