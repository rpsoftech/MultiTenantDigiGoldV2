package platform

import (
	"context"
	"errors"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pageconfig"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/support"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

type adminKey struct{}

type recordKey struct{}

func adminFrom(c fiber.Ctx) auth.PlatformAdmin {
	a, _ := c.Context().Value(adminKey{}).(auth.PlatformAdmin)
	return a
}

func recordFrom(c fiber.Ctx) tenancy.Record {
	t, _ := c.Context().Value(recordKey{}).(tenancy.Record)
	return t
}

// Routes mounts the platform API on the /platform/v1 router. It is not tenant scoped: a route about a tenant names it
// by its uuid. Middleware is attached route by route, so nothing here can fall through to a route without it.
func Routes(r fiber.Router, s *Service) {
	authn := s.authenticate()
	// For the routes an account that still has to change its password may use.
	stale := s.authenticateStale()
	god := s.require(auth.PlatformGod)
	staff := s.require(auth.PlatformGod, auth.PlatformSupport)
	fresh := s.requireFresh()
	tenant := s.tenant()

	r.Post("/auth/login", s.login)
	r.Post("/auth/login/totp", s.loginTOTP)
	r.Post("/auth/login/totp/setup", s.totpSetup)
	r.Post("/auth/login/totp/confirm", s.totpConfirm)
	r.Get("/auth/me", stale, staff, s.me)
	r.Post("/auth/logout", stale, staff, s.logout)
	r.Post("/auth/reverify", stale, staff, s.reverify)
	r.Post("/auth/password", stale, staff, s.changePassword)
	// Public: a shop's acting page asks before anybody is signed in there.
	r.Get("/shop-panel", s.shopPanel)

	r.Post("/admins/:uuid/password-reset", authn, god, fresh, s.resetPassword)
	r.Get("/audit", authn, god, s.auditTrail)

	r.Get("/admins", authn, god, s.listAdmins)
	r.Post("/admins", authn, god, fresh, s.createAdmin)
	r.Patch("/admins/:uuid", authn, god, fresh, s.updateAdmin)

	r.Get("/terms", authn, god, s.listTerms)
	r.Post("/terms", authn, god, fresh, s.publishTerms)

	r.Get("/tenants", authn, staff, s.listTenants)
	r.Post("/tenants", authn, god, s.onboard)
	r.Get("/tenants/:tenant", authn, staff, tenant, s.getTenant)
	r.Put("/tenants/:tenant/status", authn, god, tenant, s.setStatus)
	r.Put("/tenants/:tenant/plan", authn, god, tenant, s.setPlan)
	r.Put("/tenants/:tenant/platform-default", authn, god, tenant, s.setDefault)
	r.Post("/tenants/:tenant/impersonations", authn, god, fresh, tenant, s.impersonate)
	r.Delete("/impersonations/:uuid", authn, god, s.endImpersonation)
	r.Put("/tenants/:tenant/name", authn, god, fresh, tenant, s.rename)
	r.Post("/tenants/:tenant/domains", authn, god, fresh, tenant, s.addDomain)
	r.Post("/tenants/:tenant/domains/:domain/verify", authn, god, fresh, tenant, s.verifyDomain)
	r.Put("/tenants/:tenant/domains/:domain/primary", authn, god, fresh, tenant, s.primaryDomain)
	r.Delete("/tenants/:tenant/domains/:domain", authn, god, fresh, tenant, s.removeDomain)

	// The groups carry no middleware of their own: the routes below get it one by one.
	one := r.Group("/tenants/:tenant")
	pageconfig.PlatformRoutes(one, s.PageConfig, s.Log, func(c fiber.Ctx) pageconfig.Actor {
		return pageconfig.Actor{StaffID: adminFrom(c).StaffID, IP: c.IP()}
	}, authn, staff, tenant)
	if s.Providers != nil {
		tenantconfig.PlatformRoutes(one, s.Providers, s.Log, func(c fiber.Ctx) tenantconfig.Actor {
			return tenantconfig.Actor{StaffID: adminFrom(c).StaffID, IP: c.IP()}
		}, authn, god, tenant)
	}
}

// SupportAuth authenticates platform users for the support ticket routes (support.PlatformRoutes).
func (s *Service) SupportAuth() fiber.Handler {
	return func(c fiber.Ctx) error {
		a, err := s.current(c)
		if err != nil {
			return s.fail(c, err)
		}
		c.SetContext(support.WithPlatformUser(c.Context(), support.PlatformUser{UUID: a.UUID, Role: a.Role}))
		return c.Next()
	}
}

// ---------------------------------------------------------------- middleware

// signedIn authenticates the bearer token and marks the request context as the platform user's.
func (s *Service) signedIn(c fiber.Ctx) (auth.PlatformAdmin, error) {
	h := c.Get("Authorization")
	const prefix = "Bearer "
	if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return auth.PlatformAdmin{}, auth.ErrUnauthorized
	}
	a, err := s.Auth.PlatformAuthenticate(c.Context(), strings.TrimSpace(h[len(prefix):]))
	if err != nil {
		return auth.PlatformAdmin{}, err
	}
	ctx := context.WithValue(c.Context(), adminKey{}, a)
	ctx = db.WithActor(ctx, db.Actor{Kind: db.ActorStaff, Ref: a.UUID})
	ctx = db.WithOperator(ctx, db.Operator{Kind: db.OperatorPlatform, ID: a.StaffID})
	c.SetContext(ctx)
	return a, nil
}

// current is signedIn for an account that may work: one with a reset password has to change it first.
func (s *Service) current(c fiber.Ctx) (auth.PlatformAdmin, error) {
	a, err := s.signedIn(c)
	if err == nil && a.PasswordChangeRequired {
		return a, errPasswordChange
	}
	return a, err
}

func (s *Service) authenticate() fiber.Handler {
	return func(c fiber.Ctx) error {
		if _, err := s.current(c); err != nil {
			return s.fail(c, err)
		}
		return c.Next()
	}
}

func (s *Service) authenticateStale() fiber.Handler {
	return func(c fiber.Ctx) error {
		if _, err := s.signedIn(c); err != nil {
			return s.fail(c, err)
		}
		return c.Next()
	}
}

// require refuses every role that is not named.
func (s *Service) require(roles ...string) fiber.Handler {
	return func(c fiber.Ctx) error {
		role := adminFrom(c).Role
		for _, r := range roles {
			if role != "" && role == r {
				return c.Next()
			}
		}
		return httpx.Error(c, fiber.StatusForbidden, "forbidden", "not allowed")
	}
}

func (s *Service) requireFresh() fiber.Handler {
	return func(c fiber.Ctx) error {
		if !s.Auth.Fresh(adminFrom(c)) {
			return s.fail(c, auth.ErrReverifyRequired)
		}
		return c.Next()
	}
}

// tenant puts the tenant named by :tenant in the context, whatever its status: the platform manages suspended ones too.
func (s *Service) tenant() fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := uuid.Parse(c.Params("tenant"))
		if err != nil {
			return txhttp.NotFound(c)
		}
		rows, err := s.Tenants.Get(c.Context(), id.String())
		if err != nil {
			return txhttp.Internal(c, s.Log, err)
		}
		if len(rows) != 1 {
			return txhttp.NotFound(c)
		}
		t := rows[0]
		ctx := context.WithValue(c.Context(), recordKey{}, t)
		ctx = tenancy.NewContext(ctx, tenancy.Tenant{ID: t.ID, UUID: t.UUID, Name: t.Name, Status: t.Status, ExportUntil: t.ExportUntil})
		c.SetContext(db.WithTenantID(ctx, t.ID))
		return c.Next()
	}
}

// ---------------------------------------------------------------- errors

func unauthorized(c fiber.Ctx) error {
	c.Set("WWW-Authenticate", "Bearer")
	return httpx.Error(c, fiber.StatusUnauthorized, "unauthorized", "sign in required")
}

func meta(c fiber.Ctx) auth.Meta { return auth.Meta{IP: c.IP(), UserAgent: c.Get("User-Agent")} }

func (s *Service) fail(c fiber.Ctx, err error) error {
	var rl *auth.RateLimitedError
	if handled, answer := s.domainFail(c, err); handled {
		return answer
	}
	switch {
	case errors.As(err, &rl):
		c.Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(rl.RetryAfter.Seconds())))))
		return httpx.Error(c, fiber.StatusTooManyRequests, "rate_limited", "too many attempts, try again later")
	case errors.Is(err, auth.ErrUnauthorized):
		return unauthorized(c)
	case errors.Is(err, auth.ErrInvalidCredentials):
		return httpx.Error(c, fiber.StatusUnauthorized, "invalid_credentials", "wrong email or password")
	case errors.Is(err, auth.ErrInvalidCode):
		return httpx.Error(c, fiber.StatusUnauthorized, "invalid_code", "wrong or expired code")
	case errors.Is(err, auth.ErrReverifyRequired):
		return httpx.Error(c, fiber.StatusForbidden, "reverify_required", "enter your authenticator code again")
	case errors.Is(err, errPasswordChange):
		return httpx.Error(c, fiber.StatusForbidden, "password_change_required", "choose a new password first")
	case errors.Is(err, auth.ErrWrongPassword):
		return httpx.Error(c, fiber.StatusBadRequest, "wrong_password", "the current password is wrong")
	case errors.Is(err, auth.ErrSamePassword):
		return httpx.Error(c, fiber.StatusBadRequest, "same_password", "the new password is the current one")
	case errors.Is(err, auth.ErrBadCursor):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "after is not a page of this list")
	case errors.Is(err, auth.ErrForbidden):
		return httpx.Error(c, fiber.StatusForbidden, "forbidden", "not allowed")
	case errors.Is(err, auth.ErrMFAUnavailable):
		s.Log.ErrorContext(c.Context(), "platform sign in needs master keys (SECRETS_KEYS)", "path", c.Path())
		return httpx.Error(c, fiber.StatusServiceUnavailable, "two_factor_unavailable", "two factor sign in is not available")
	case errors.Is(err, auth.ErrAlreadyEnrolled):
		return httpx.Error(c, fiber.StatusConflict, "already_enrolled", "two factor is already set up")
	case errors.Is(err, auth.ErrNotEnrolled):
		return httpx.Error(c, fiber.StatusConflict, "not_enrolled", "two factor is not set up")
	case errors.Is(err, auth.ErrNotFound), errors.Is(err, tenancy.ErrNotFound):
		return txhttp.NotFound(c)
	case errors.Is(err, auth.ErrInvalidEmail):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "invalid email address")
	case errors.Is(err, auth.ErrWeakPassword):
		return httpx.Error(c, fiber.StatusBadRequest, "weak_password", "the password needs at least "+strconv.Itoa(auth.MinPasswordLength)+" characters")
	case errors.Is(err, auth.ErrPlatformRole):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "role must be support or god")
	case errors.Is(err, auth.ErrReason):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "a reason of 1 to 500 characters is required")
	case errors.Is(err, auth.ErrSelf):
		return httpx.Error(c, fiber.StatusConflict, "own_account", "you cannot change your own account")
	case errors.Is(err, auth.ErrPlatformTaken):
		return httpx.Error(c, fiber.StatusConflict, "email_taken", "a platform account already uses this email")
	case errors.Is(err, auth.ErrShopAccount):
		return httpx.Error(c, fiber.StatusConflict, "shop_account", "this email belongs to a shop account")
	case errors.Is(err, auth.ErrPlatformEmail):
		return httpx.Error(c, fiber.StatusConflict, "platform_account", "this email belongs to a platform account")
	case errors.Is(err, ErrDomainTaken):
		return httpx.Error(c, fiber.StatusConflict, "domain_taken", "the domain already belongs to another tenant")
	case errors.Is(err, ErrInvalid):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", strings.TrimPrefix(err.Error(), ErrInvalid.Error()+": "))
	}
	return txhttp.Internal(c, s.Log, err)
}

// ---------------------------------------------------------------- sign in

func noStore(c fiber.Ctx) { c.Set(fiber.HeaderCacheControl, "no-store") }

func (s *Service) login(c fiber.Ctx) error {
	var in struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if c.Bind().JSON(&in) != nil || in.Email == "" || in.Password == "" {
		return txhttp.BadBody(c)
	}
	ch, err := s.Auth.PlatformLogin(c.Context(), in.Email, in.Password, meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	noStore(c)
	return c.JSON(fiber.Map{"mfa": ch})
}

func (s *Service) loginTOTP(c fiber.Ctx) error {
	var in struct {
		MFAToken     string `json:"mfa_token"`
		Code         string `json:"code"`
		RecoveryCode string `json:"recovery_code"`
	}
	if c.Bind().JSON(&in) != nil || in.MFAToken == "" || (in.Code == "") == (in.RecoveryCode == "") {
		return txhttp.BadBody(c)
	}
	t, err := s.Auth.PlatformVerifyMFA(c.Context(), in.MFAToken, in.Code, in.RecoveryCode, meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	noStore(c)
	return c.JSON(t)
}

func (s *Service) totpSetup(c fiber.Ctx) error {
	var in struct {
		MFAToken string `json:"mfa_token"`
	}
	if c.Bind().JSON(&in) != nil || in.MFAToken == "" {
		return txhttp.BadBody(c)
	}
	e, err := s.Auth.PlatformBeginEnrollment(c.Context(), in.MFAToken, meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	noStore(c)
	return c.JSON(e)
}

func (s *Service) totpConfirm(c fiber.Ctx) error {
	var in struct {
		MFAToken string `json:"mfa_token"`
		Code     string `json:"code"`
	}
	if c.Bind().JSON(&in) != nil || in.MFAToken == "" || in.Code == "" {
		return txhttp.BadBody(c)
	}
	t, err := s.Auth.PlatformConfirmEnrollment(c.Context(), in.MFAToken, in.Code, meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	noStore(c)
	return c.JSON(t)
}

func (s *Service) me(c fiber.Ctx) error {
	a := adminFrom(c)
	return c.JSON(fiber.Map{"uuid": a.UUID, "email": a.Email, "role": a.Role, "session": a.SessionUUID, "reverified": s.Auth.Fresh(a),
		"password_change_required": a.PasswordChangeRequired})
}

func (s *Service) logout(c fiber.Ctx) error {
	if err := s.Auth.PlatformLogout(c.Context(), adminFrom(c), meta(c)); err != nil {
		return s.fail(c, err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

func (s *Service) reverify(c fiber.Ctx) error {
	var in struct {
		Code string `json:"code"`
	}
	if c.Bind().JSON(&in) != nil || in.Code == "" {
		return txhttp.BadBody(c)
	}
	until, err := s.Auth.PlatformReverify(c.Context(), adminFrom(c), in.Code, meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(fiber.Map{"reverified_until": until.UTC()})
}

// ---------------------------------------------------------------- pages

const (
	defaultPage = 50
	maxPage     = 200
)

// page reads ?after= (the uuid the previous page ended with) and ?limit=.
func page(c fiber.Ctx) (after string, limit int, ok bool) {
	limit = defaultPage
	if raw := c.Query("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return "", 0, false
		}
		limit = min(n, maxPage)
	}
	if raw := c.Query("after"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			return "", 0, false
		}
		after = id.String()
	}
	return after, limit, true
}

func badPage(c fiber.Ctx) error {
	return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "limit must be a whole number of 1 or more and after a uuid")
}

// ---------------------------------------------------------------- platform users

func (s *Service) listAdmins(c fiber.Ctx) error {
	after, limit, ok := page(c)
	if !ok {
		return badPage(c)
	}
	rows, err := s.Auth.PlatformAccounts(c.Context(), after, limit+1)
	if err != nil {
		return s.fail(c, err)
	}
	out := fiber.Map{}
	if len(rows) > limit {
		rows = rows[:limit]
		out["next"] = rows[limit-1].UUID
	}
	out["items"] = rows
	return c.JSON(out)
}

func (s *Service) createAdmin(c fiber.Ctx) error {
	var in struct {
		Email    string `json:"email"`
		Role     string `json:"role"`
		Password string `json:"password"`
	}
	if c.Bind().JSON(&in) != nil || in.Email == "" || in.Role == "" || in.Password == "" {
		return txhttp.BadBody(c)
	}
	by := adminFrom(c)
	a, err := s.Auth.CreatePlatformAccount(c.Context(), &by, in.Email, in.Role, in.Password, meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	return c.Status(fiber.StatusCreated).JSON(a)
}

func (s *Service) updateAdmin(c fiber.Ctx) error {
	var in struct {
		Active *bool `json:"active"`
	}
	if c.Bind().JSON(&in) != nil || in.Active == nil {
		return txhttp.BadBody(c)
	}
	if err := s.Auth.SetPlatformAccountActive(c.Context(), adminFrom(c), c.Params("uuid"), *in.Active, meta(c)); err != nil {
		return s.fail(c, err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}

// ---------------------------------------------------------------- tenants

type tenantJSON struct {
	UUID            string   `json:"uuid"`
	Name            string   `json:"name"`
	Status          string   `json:"status"`
	Plan            string   `json:"plan"`
	ExportUntil     string   `json:"export_until,omitempty"`
	PlatformDefault bool     `json:"platform_default"`
	Domains         []string `json:"domains"`
	// DomainRecords is filled in answers about one tenant, not in the list.
	DomainRecords []domainJSON `json:"domain_records,omitempty"`
	CreatedAt     time.Time    `json:"created_at"`
}

func toJSON(t tenancy.Record) tenantJSON {
	out := tenantJSON{UUID: t.UUID, Name: t.Name, Status: string(t.Status), Plan: t.BillingModel,
		PlatformDefault: t.PlatformDefault, Domains: t.Domains, CreatedAt: t.CreatedAt}
	if t.ExportUntil != nil {
		out.ExportUntil = t.ExportUntil.Format(time.DateOnly)
	}
	return out
}

func (s *Service) listTenants(c fiber.Ctx) error {
	after, limit, ok := page(c)
	if !ok {
		return badPage(c)
	}
	rows, err := s.Tenants.Page(c.Context(), after, limit+1)
	if err != nil {
		return s.fail(c, err)
	}
	out := fiber.Map{}
	if len(rows) > limit {
		rows = rows[:limit]
		out["next"] = rows[limit-1].UUID
	}
	items := make([]tenantJSON, 0, len(rows))
	for _, t := range rows {
		items = append(items, toJSON(t))
	}
	out["items"] = items
	return c.JSON(out)
}

func (s *Service) getTenant(c fiber.Ctx) error { return s.respond(c, fiber.StatusOK, recordFrom(c)) }

// answer reads the tenant again after a change.
func (s *Service) answer(c fiber.Ctx, status int, tenantUUID string) error {
	rows, err := s.Tenants.Get(c.Context(), tenantUUID)
	if err != nil {
		return s.fail(c, err)
	}
	if len(rows) != 1 {
		return txhttp.NotFound(c)
	}
	return s.respond(c, status, rows[0])
}

func validPlan(p string) bool {
	return p == tenancy.BillingSubscription || p == tenancy.BillingPerTransaction
}

func (s *Service) onboard(c fiber.Ctx) error {
	var in struct {
		Name          string `json:"name"`
		Domain        string `json:"domain"`
		OwnerEmail    string `json:"owner_email"`
		OwnerPassword string `json:"owner_password"`
		Plan          string `json:"plan"`
	}
	if c.Bind().JSON(&in) != nil || in.Name == "" || in.Domain == "" || in.OwnerEmail == "" || in.OwnerPassword == "" ||
		(in.Plan != "" && !validPlan(in.Plan)) {
		return txhttp.BadBody(c)
	}
	// The names shops point their domains at are not a shop's to take. PLATFORM_DOMAIN itself may be the first
	// shop's domain (docs/deployment.md), so onboarding allows it.
	if d, err := tenancy.ParseDomain(in.Domain); err == nil && s.Domains.IsTarget(d) {
		return platformDomain(c)
	}
	out, err := s.Onboard(c.Context(), Onboarding{Name: in.Name, Domain: in.Domain, OwnerEmail: in.OwnerEmail, OwnerPassword: in.OwnerPassword, Plan: in.Plan})
	if err != nil {
		return s.fail(c, err)
	}
	rows, err := s.Tenants.Get(c.Context(), out.TenantUUID)
	if err != nil || len(rows) != 1 {
		return txhttp.Internal(c, s.Log, errors.Join(errors.New("platform: created tenant not found"), err))
	}
	t := rows[0]
	// A repeat changes nothing, the plan included.
	if out.Existed {
		return s.respond(c, fiber.StatusOK, t)
	}
	s.invalidate(c.Context(), t.Domains) // the domain may be cached as unknown
	return s.respond(c, fiber.StatusCreated, t)
}

func (s *Service) changePlan(c fiber.Ctx, t tenancy.Record, plan string) error {
	return s.change(c.Context(), t, "tenant_plan_changed", map[string]any{"from": t.BillingModel, "to": plan}, c.IP(),
		func(ctx context.Context, tx pgx.Tx) error { return tenancy.SetBilling(ctx, tx, plan) })
}

func (s *Service) setPlan(c fiber.Ctx) error {
	var in struct {
		Plan string `json:"plan"`
	}
	if c.Bind().JSON(&in) != nil || !validPlan(in.Plan) {
		return txhttp.BadBody(c)
	}
	t := recordFrom(c)
	if err := s.changePlan(c, t, in.Plan); err != nil {
		return s.fail(c, err)
	}
	return s.answer(c, fiber.StatusOK, t.UUID)
}

func (s *Service) setStatus(c fiber.Ctx) error {
	var in struct {
		Status      string `json:"status"`
		ExportUntil string `json:"export_until"`
	}
	if c.Bind().JSON(&in) != nil {
		return txhttp.BadBody(c)
	}
	status := tenancy.Status(in.Status)
	var until *time.Time
	switch status {
	case tenancy.StatusLapsed:
		// A lapsed shop can export until this date, so it cannot be left out.
		d, err := time.Parse(time.DateOnly, in.ExportUntil)
		if err != nil {
			return txhttp.BadBody(c)
		}
		until = &d
	case tenancy.StatusActive, tenancy.StatusSuspended:
		if in.ExportUntil != "" {
			return txhttp.BadBody(c)
		}
	default:
		return txhttp.BadBody(c)
	}
	t := recordFrom(c)
	detail := map[string]any{"from": string(t.Status), "to": string(status)}
	if until != nil {
		detail["export_until"] = in.ExportUntil
	}
	if err := s.change(c.Context(), t, "tenant_status_changed", detail, c.IP(),
		func(ctx context.Context, tx pgx.Tx) error { return tenancy.SetStatus(ctx, tx, status, until) }); err != nil {
		return s.fail(c, err)
	}
	return s.answer(c, fiber.StatusOK, t.UUID)
}

// setDefault sets the tenant whose messaging settings other tenants fall back to.
func (s *Service) setDefault(c fiber.Ctx) error {
	var in struct {
		Enabled *bool `json:"enabled"`
	}
	if c.Bind().JSON(&in) != nil || in.Enabled == nil {
		return txhttp.BadBody(c)
	}
	t := recordFrom(c)
	if err := s.change(c.Context(), t, "tenant_platform_default_changed", map[string]any{"enabled": *in.Enabled}, c.IP(),
		func(ctx context.Context, tx pgx.Tx) error { return tenancy.SetPlatformDefault(ctx, tx, *in.Enabled) }); err != nil {
		return s.fail(c, err)
	}
	return s.answer(c, fiber.StatusOK, t.UUID)
}

// ---------------------------------------------------------------- impersonation

func (s *Service) impersonate(c fiber.Ctx) error {
	var in struct {
		Reason string `json:"reason"`
	}
	if c.Bind().JSON(&in) != nil {
		return txhttp.BadBody(c)
	}
	g, err := s.Auth.StartImpersonation(c.Context(), adminFrom(c), in.Reason, meta(c))
	if err != nil {
		return s.fail(c, err)
	}
	noStore(c)
	return c.Status(fiber.StatusCreated).JSON(g)
}

func (s *Service) endImpersonation(c fiber.Ctx) error {
	if err := s.Auth.EndImpersonation(c.Context(), adminFrom(c), c.Params("uuid"), meta(c)); err != nil {
		return s.fail(c, err)
	}
	return c.SendStatus(fiber.StatusNoContent)
}
