package auth

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
)

type principalKey struct{}

// PrincipalFrom returns the authenticated caller stored by RequireAuth.
func PrincipalFrom(ctx context.Context) (Principal, bool) {
	p, ok := ctx.Value(principalKey{}).(Principal)
	return p, ok
}

// Register mounts the auth routes on a tenant scoped router (the /v1 group).
func Register(r fiber.Router, s *Service) {
	registerStaffAdmin(r, s)
	registerCustomerSearch(r, s)
	registerCustomerList(r, s)
	registerProfile(r, s)
	g := r.Group("/auth")
	g.Post("/staff/login", s.staffLogin)
	g.Post("/staff/login/totp", s.staffLoginTOTP)
	g.Post("/staff/login/totp/setup", s.staffLoginTOTPSetup)
	g.Post("/staff/login/totp/confirm", s.staffLoginTOTPConfirm)
	g.Post("/staff/password/forgot", s.passwordResetRequest)
	g.Post("/staff/password/reset", s.passwordReset)
	g.Post("/customer/otp/request", s.otpRequest)
	g.Post("/customer/otp/verify", s.otpVerify)
	g.Post("/refresh", s.refresh)

	authed := g.Group("", s.RequireAuth())
	authed.Get("/me", s.me)
	authed.Post("/logout", s.logout)
	authed.Post("/logout-all", s.logoutAll)
	anyStaff := s.RequireRole(RoleOwner, RoleCounterStaff, RoleAccountant)
	// A platform user acting for a shop must not set up a factor inside it.
	authed.Post("/staff/totp/setup", anyStaff, ownAccountOnly, s.totpSetup)
	authed.Post("/staff/totp/confirm", anyStaff, ownAccountOnly, s.totpConfirm)
	authed.Post("/staff/totp/recovery-codes", anyStaff, ownAccountOnly, s.totpRecoveryCodes)
	authed.Post("/sessions/:uuid/revoke", s.RequireRole(RoleOwner), s.revokeSession)
	authed.Post("/staff/password", anyStaff, ownAccountOnly, s.changePassword)
}

// RequireAuth is middleware that requires a valid bearer access token.
func (s *Service) RequireAuth() fiber.Handler {
	return func(c fiber.Ctx) error {
		h := c.Get("Authorization")
		const prefix = "Bearer "
		if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
			return unauthorized(c)
		}
		p, err := s.Authenticate(c.Context(), strings.TrimSpace(h[len(prefix):]))
		if err != nil {
			if errors.Is(err, ErrUnauthorized) {
				return unauthorized(c)
			}
			return s.fail(c, err)
		}
		ctx := context.WithValue(c.Context(), principalKey{}, p)
		// The change log records the caller of every write made for this request.
		ctx = db.WithActor(ctx, db.Actor{Kind: p.Type, Ref: p.SubjectUUID})
		if p.Impersonation != nil {
			ctx = db.WithOperator(ctx, db.Operator{Kind: db.OperatorImpersonation, ID: p.Impersonation.AdminID})
			if err := s.recordImpersonatedRequest(ctx, p, c.Method(), c.Path(), meta(c)); err != nil {
				return s.fail(c, err)
			}
		}
		c.SetContext(ctx)
		return c.Next()
	}
}

// RequireRole allows only staff holding one of the roles. Use it after RequireAuth.
func (s *Service) RequireRole(roles ...string) fiber.Handler {
	return func(c fiber.Ctx) error {
		p, ok := PrincipalFrom(c.Context())
		if !ok {
			return unauthorized(c)
		}
		if p.Type == SubjectStaff {
			for _, r := range roles {
				if p.Role == r {
					return c.Next()
				}
			}
		}
		return httpx.Error(c, fiber.StatusForbidden, "forbidden", "not allowed")
	}
}

func ownAccountOnly(c fiber.Ctx) error {
	if p, ok := PrincipalFrom(c.Context()); !ok || p.Impersonation != nil {
		return httpx.Error(c, fiber.StatusForbidden, "forbidden", "not allowed")
	}
	return c.Next()
}

// RequireCustomer allows only customer sessions. Use it after RequireAuth.
func (s *Service) RequireCustomer() fiber.Handler {
	return func(c fiber.Ctx) error {
		if p, ok := PrincipalFrom(c.Context()); !ok {
			return unauthorized(c)
		} else if p.Type != SubjectCustomer {
			return httpx.Error(c, fiber.StatusForbidden, "forbidden", "not allowed")
		}
		return c.Next()
	}
}

func unauthorized(c fiber.Ctx) error {
	c.Set("WWW-Authenticate", "Bearer")
	return httpx.Error(c, fiber.StatusUnauthorized, "unauthorized", "sign in required")
}

func meta(c fiber.Ctx) Meta { return Meta{IP: c.IP(), UserAgent: c.Get("User-Agent")} }

// fail maps a service error to the standard error envelope.
func (s *Service) fail(c fiber.Ctx, err error) error {
	var rl *RateLimitedError
	switch {
	case errors.As(err, &rl):
		secs := int(math.Ceil(rl.RetryAfter.Seconds()))
		if secs < 1 {
			secs = 1
		}
		c.Set("Retry-After", strconv.Itoa(secs))
		return httpx.Error(c, fiber.StatusTooManyRequests, "rate_limited", "too many attempts, try again later")
	case errors.Is(err, ErrInvalidCredentials):
		return httpx.Error(c, fiber.StatusUnauthorized, "invalid_credentials", "wrong email or password")
	case errors.Is(err, ErrInvalidCode):
		return httpx.Error(c, fiber.StatusUnauthorized, "invalid_code", "wrong or expired code")
	case errors.Is(err, ErrMFAUnavailable):
		s.log.ErrorContext(c.Context(), "two factor required but no master keys are configured", "path", c.Path())
		return httpx.Error(c, fiber.StatusServiceUnavailable, "two_factor_unavailable", "two factor sign in is not available, contact support")
	case errors.Is(err, ErrAlreadyEnrolled):
		return httpx.Error(c, fiber.StatusConflict, "already_enrolled", "two factor is already set up")
	case errors.Is(err, ErrNotEnrolled):
		return httpx.Error(c, fiber.StatusConflict, "not_enrolled", "two factor is not set up")
	case errors.Is(err, ErrInvalidOTP):
		return httpx.Error(c, fiber.StatusUnauthorized, "invalid_otp", "wrong or expired code")
	case errors.Is(err, ErrInvalidPhone):
		return httpx.Error(c, fiber.StatusBadRequest, "invalid_phone", "enter a valid 10 digit mobile number")
	case errors.Is(err, ErrUnauthorized):
		return unauthorized(c)
	case errors.Is(err, ErrForbidden):
		return httpx.Error(c, fiber.StatusForbidden, "forbidden", "not allowed")
	case errors.Is(err, ErrNotFound):
		return httpx.Error(c, fiber.StatusNotFound, "not_found", "not found")
	case errors.Is(err, tenancy.ErrLapsed):
		return httpx.Error(c, fiber.StatusForbidden, "tenant_lapsed", "this shop is read only")
	case errors.Is(err, ErrSendFailed):
		return httpx.Error(c, fiber.StatusBadGateway, "otp_send_failed", "could not send the code, try again")
	}
	s.log.ErrorContext(c.Context(), "auth failed", "error", err, "path", c.Path())
	return httpx.Error(c, fiber.StatusInternalServerError, "internal", "internal error")
}

func bad(c fiber.Ctx) error {
	return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "invalid request body")
}

func (s *Service) staffLogin(c fiber.Ctx) error {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if c.Bind().JSON(&in) != nil || in.Email == "" || in.Password == "" {
		return bad(c)
	}
	t, err := s.StaffLogin(c.Context(), in.Email, in.Password, meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	if t.MFA != nil {
		// Password right, second step open: no tokens yet.
		return c.JSON(fiber.Map{"mfa": t.MFA, "subject": t.Subject})
	}
	return c.JSON(t)
}

func (s *Service) otpRequest(c fiber.Ctx) error {
	var in struct {
		Phone string `json:"phone"`
	}
	if c.Bind().JSON(&in) != nil {
		return bad(c)
	}
	r, err := s.RequestOTP(c.Context(), in.Phone, meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	return c.Status(fiber.StatusAccepted).JSON(fiber.Map{
		"expires_in_seconds":   int(r.ExpiresIn.Seconds()),
		"resend_after_seconds": int(r.ResendAfter.Seconds()),
	})
}

func (s *Service) otpVerify(c fiber.Ctx) error {
	var in struct {
		Phone string `json:"phone"`
		OTP   string `json:"otp"`
	}
	if c.Bind().JSON(&in) != nil || in.OTP == "" {
		return bad(c)
	}
	t, err := s.VerifyOTP(c.Context(), in.Phone, in.OTP, meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(t)
}

func (s *Service) refresh(c fiber.Ctx) error {
	var in struct {
		RefreshToken string `json:"refresh_token"`
	}
	if c.Bind().JSON(&in) != nil || in.RefreshToken == "" {
		return bad(c)
	}
	t, err := s.Refresh(c.Context(), in.RefreshToken, meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(t)
}

func (s *Service) me(c fiber.Ctx) error {
	p, _ := PrincipalFrom(c.Context())
	sub := fiber.Map{"type": p.Type, "uuid": p.SubjectUUID}
	if p.Type == SubjectStaff {
		sub["role"] = p.Role
	}
	out := fiber.Map{"session": p.SessionUUID, "subject": sub}
	if p.Impersonation != nil {
		sub["impersonated"] = true
		// Seconds, not a time of day: the screen's clock may be wrong.
		out["expires_in_seconds"] = max(0, int(p.Impersonation.ExpiresAt.Sub(s.Now()).Seconds()))
	}
	return c.JSON(out)
}

func (s *Service) logout(c fiber.Ctx) error {
	p, _ := PrincipalFrom(c.Context())
	if err := s.Logout(c.Context(), p, meta(c)); err != nil {
		return s.fail(c, err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (s *Service) logoutAll(c fiber.Ctx) error {
	p, _ := PrincipalFrom(c.Context())
	if err := s.LogoutAll(c.Context(), p, meta(c)); err != nil {
		return s.fail(c, err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (s *Service) revokeSession(c fiber.Ctx) error {
	p, _ := PrincipalFrom(c.Context())
	id := c.Params("uuid")
	if !validUUID(id) {
		return httpx.Error(c, fiber.StatusNotFound, "not_found", "not found")
	}
	if err := s.RevokeSession(c.Context(), p, id, meta(c)); err != nil {
		return s.fail(c, err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (s *Service) staffLoginTOTP(c fiber.Ctx) error {
	var in struct {
		MFAToken     string `json:"mfa_token"`
		Code         string `json:"code"`
		RecoveryCode string `json:"recovery_code"`
	}
	if c.Bind().JSON(&in) != nil || in.MFAToken == "" || (in.Code == "") == (in.RecoveryCode == "") {
		return bad(c)
	}
	t, err := s.VerifyStaffMFA(c.Context(), in.MFAToken, in.Code, in.RecoveryCode, meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(t)
}

func (s *Service) staffLoginTOTPSetup(c fiber.Ctx) error {
	var in struct {
		MFAToken string `json:"mfa_token"`
	}
	if c.Bind().JSON(&in) != nil || in.MFAToken == "" {
		return bad(c)
	}
	e, err := s.BeginEnrollmentByChallenge(c.Context(), in.MFAToken, meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	noStore(c)
	return c.JSON(e)
}

func (s *Service) staffLoginTOTPConfirm(c fiber.Ctx) error {
	var in struct {
		MFAToken string `json:"mfa_token"`
		Code     string `json:"code"`
	}
	if c.Bind().JSON(&in) != nil || in.MFAToken == "" || in.Code == "" {
		return bad(c)
	}
	t, err := s.ConfirmEnrollmentByChallenge(c.Context(), in.MFAToken, in.Code, meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	noStore(c)
	return c.JSON(t)
}

func (s *Service) totpSetup(c fiber.Ctx) error {
	p, _ := PrincipalFrom(c.Context())
	e, err := s.BeginEnrollment(c.Context(), p, meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	noStore(c)
	return c.JSON(e)
}

func (s *Service) totpConfirm(c fiber.Ctx) error {
	var in struct {
		Code string `json:"code"`
	}
	if c.Bind().JSON(&in) != nil || in.Code == "" {
		return bad(c)
	}
	p, _ := PrincipalFrom(c.Context())
	codes, err := s.ConfirmEnrollment(c.Context(), p, in.Code, meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	noStore(c)
	return c.JSON(fiber.Map{"recovery_codes": codes})
}

func (s *Service) totpRecoveryCodes(c fiber.Ctx) error {
	var in struct {
		Code string `json:"code"`
	}
	if c.Bind().JSON(&in) != nil || in.Code == "" {
		return bad(c)
	}
	p, _ := PrincipalFrom(c.Context())
	codes, err := s.NewRecoveryCodes(c.Context(), p, in.Code, meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	noStore(c)
	return c.JSON(fiber.Map{"recovery_codes": codes})
}

// noStore keeps secrets shown once out of any cache.
func noStore(c fiber.Ctx) { c.Set("Cache-Control", "no-store") }
