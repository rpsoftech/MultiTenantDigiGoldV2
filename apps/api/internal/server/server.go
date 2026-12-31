// Package server builds the Fiber application.
package server

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/apidocs"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/apikeys"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/backup"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/counter"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/fraud"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/invoice"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/kyc"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/media"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notifydelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pageconfig"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/platform"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/recon"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/support"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/vendorbuy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/webhooks"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/withdrawal"
	"go.opentelemetry.io/otel/trace"
)

// Build information, set at link time.
var (
	Version   = "dev"
	Commit    = "unknown"
	BuildTime = "unknown"
)

// Pinger is anything that can report whether it is reachable.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Deps are the collaborators the HTTP layer needs.
type Deps struct {
	Logger   *slog.Logger
	DB       Pinger
	Redis    Pinger // optional
	Resolver *tenancy.Resolver
	// Wallet serves the customer's balance and passbook under /v1/wallet. It needs Auth and is optional.
	Wallet *ledger.Reader
	// Plans mounts the customer's own savings plan routes under /v1. It needs Auth and is optional. It is a function
	// so that this package, which runs no jobs, does not depend on the package that also holds the debit scheduler.
	Plans func(v1 fiber.Router, a *auth.Service)
	// Pricing serves prices and quotes under /v1 when set.
	Pricing *pricing.Service
	// Customer returns the signed in customer's public uuid. Quote routes exist only when it is set.
	Customer pricing.CustomerFunc
	// PricingAdmin serves the owner's pricing settings under /v1/admin/pricing. It needs Auth.
	PricingAdmin *pricing.Admin
	// TLSAskToken is the shared secret required by /internal/tls/ask. Empty disables the endpoint.
	TLSAskToken string
	// Domains says where a shop's own domain must point to be verified. The platform API uses it.
	Domains tenancy.DomainPolicy
	// Auth serves /v1/auth. Optional: without it the auth routes are not mounted.
	Auth *auth.Service
	// Counter serves /v1/counter/credits and Withdrawal serves /v1/withdrawals. Both need Auth and are optional.
	Counter    *counter.Service
	Withdrawal *withdrawal.Service
	// Purchase serves /v1/purchases and the payment webhook. It needs Auth and per-tenant provider credentials, and is optional.
	Purchase *purchase.Service
	// Recon serves the read routes of the daily reconciliation reports under /v1/admin/reconciliation. It needs Auth.
	Recon *recon.Service
	// VendorOrders serves the staff routes of the vendor orders under /v1/admin/vendor-orders. It needs Auth.
	VendorOrders *vendorbuy.Service
	// Backup serves the tenant export routes under /v1/admin/exports and /v1/exports/download. It needs Auth.
	Backup *backup.Service
	// Invoice serves the GST invoices, credit notes and monthly statements under /v1/invoices, /v1/statements,
	// /v1/admin/invoices and the expiring download links under /v1/documents. It needs Auth and is optional.
	Invoice *invoice.Service
	// KYC serves /v1/kyc. It needs Auth and is optional.
	KYC *kyc.Service
	// ProviderConfigs serves /v1/admin/provider-configs (the owner sets, rotates and revokes the tenant's own provider
	// credentials). It needs Auth and is optional: it is set when SECRETS_KEYS is.
	ProviderConfigs *tenantconfig.Service
	// APIKeys serves /v1/admin/api-keys (the owner makes and revokes keys) and the key authenticated routes under
	// /integration/v1. It needs Auth and is optional.
	APIKeys *apikeys.Service
	// Webhooks serves /v1/admin/webhooks, /v1/admin/webhook-deliveries and the key authenticated delivery routes. It
	// needs Auth and is optional; the key authenticated routes also need APIKeys.
	Webhooks *webhooks.Service
	// Support serves /v1/support (customers and tenant staff). It needs Auth and is optional. SupportPlatformAuth
	// authenticates platform support users for /platform/v1/support (it puts support.WithPlatformUser in the request
	// context); those routes exist only when it is set, which waits for the platform sign in.
	Support             *support.Service
	SupportPlatformAuth fiber.Handler
	// Platform serves the platform (super admin) API under /platform/v1. Optional.
	Platform *platform.Service
	// Fraud serves /v1/admin/fraud (the owner reviews flags and sets the limits). It needs Auth and is optional.
	Fraud *fraud.Service
	// Notifications applies delivery status callbacks of message providers at /webhooks/notifications/:provider.
	// Optional.
	Notifications *notifydelivery.Ingestor
	// PageConfig serves the live page config at /v1/page-config, at /v1/tenants/:tenant_uuid/page-config when the
	// resolver's store can look up a uuid, and, with Auth, the owner's version routes under
	// /v1/admin/page-config. Optional.
	PageConfig *pageconfig.Service
	// Media serves a shop's uploaded pictures at /v1/media/:uuid and, with Auth, takes uploads under
	// /v1/admin/media. It is set even when no store is configured, so that the routes can say so. Optional.
	Media *media.Service
	// TrustedProxies lists the IPs or CIDRs of reverse proxies. Only requests from them may set the client
	// address through X-Forwarded-For. Empty trusts loopback and private ranges (the container network).
	TrustedProxies []string
	// Tracer makes a span per request. Nil when telemetry is off.
	Tracer trace.Tracer
}

// ErrBadDeps is returned by New when a required collaborator is missing.
var ErrBadDeps = errors.New("server: missing dependency")

func (d Deps) validate() error {
	switch {
	case d.Logger == nil:
		return fmt.Errorf("%w: Logger", ErrBadDeps)
	case d.DB == nil:
		return fmt.Errorf("%w: DB", ErrBadDeps)
	case d.Resolver == nil || d.Resolver.Store == nil:
		return fmt.Errorf("%w: Resolver with Store", ErrBadDeps)
	}
	return nil
}

// New builds the app. Operational routes are served for any host. Everything under /v1 is tenant scoped, by domain
// except where said otherwise.
func New(d Deps) (*fiber.App, error) {
	if err := d.validate(); err != nil {
		return nil, err
	}
	app := fiber.New(fiber.Config{
		// Behind the edge proxy the peer address is the proxy. Believe X-Forwarded-For only from trusted
		// proxies, so per-IP rate limits see the real client and a client cannot spoof its own address.
		ProxyHeader:      fiber.HeaderXForwardedFor,
		TrustProxy:       true,
		TrustProxyConfig: trustProxyConfig(d.TrustedProxies),
		ErrorHandler:     errorHandler(d.Logger),
		ReadTimeout:      15 * time.Second,
		WriteTimeout:     30 * time.Second,
		IdleTimeout:      60 * time.Second,
	})
	app.Use(requestID())
	if d.Tracer != nil {
		app.Use(traceRequests(d.Tracer))
	}
	app.Use(accessLog(d.Logger))
	app.Use(recoverer(d.Logger)) // inside the access log, so a panic is logged as the 500 the client got

	if d.Notifications != nil {
		notifydelivery.Mount(app, d.Notifications)
	}

	app.Get("/healthz", health)
	app.Get("/readyz", ready(d))
	app.Get("/version", version)
	// Used by the edge proxy to decide whether to issue a certificate for a domain. Not tenant scoped.
	// It needs the shared secret, and does not exist at all when none is configured.
	if d.TLSAskToken != "" {
		app.Get("/internal/tls/ask", tlsAsk(d))
	}

	// API documentation is served only where API_DOCS_ENABLED is "true" (staging).
	apidocs.Mount(app, os.Getenv("API_DOCS_ENABLED") == "true")

	// The one /v1 route whose tenant comes from the path. It is mounted before the group so that the domain
	// middleware never runs for it: the mobile app calls it on a host that need not be the shop's domain.
	if d.PageConfig != nil {
		if tenants, ok := d.Resolver.Store.(tenancy.UUIDStore); ok {
			pageconfig.TenantRoutes(app.Group("/v1"), tenants, d.PageConfig, d.Logger)
		}
	}

	// Before the /v1 group, so the shop status check does not apply: a payment must be taken whatever happened to the shop.
	if d.Purchase != nil && d.Auth != nil {
		purchase.WebhookRoute(app, tenancy.AnyStatus(d.Resolver, d.Logger), d.Purchase)
	}
	v1 := app.Group("/v1", tenancy.Middleware(d.Resolver, d.Logger))
	v1.Get("/tenant", currentTenant)
	if d.PageConfig != nil {
		pageconfig.PublicRoutes(v1, d.PageConfig, d.Logger)
		if d.Auth != nil {
			pageconfig.AdminRoutes(v1, d.PageConfig, d.Auth, d.Logger)
		}
	}
	if d.Auth != nil {
		auth.Register(v1, d.Auth)
	}
	if d.Media != nil {
		media.PublicRoutes(v1, d.Media, d.Logger)
		if d.Auth != nil {
			media.AdminRoutes(v1, d.Media, d.Auth, d.Logger)
		}
	}

	registerPricing(v1, d)
	registerLedgerFlows(v1, d)
	registerVault(v1, d)
	if d.ProviderConfigs != nil && d.Auth != nil {
		tenantconfig.Routes(v1, d.ProviderConfigs, d.Auth, d.Logger)
	}
	if d.APIKeys != nil && d.Auth != nil {
		apikeys.Routes(v1, d.APIKeys, d.Auth, d.Logger)
		integration := apikeys.Mount(app, d.APIKeys, d.Logger)
		if d.Webhooks != nil {
			webhooks.IntegrationRoutes(integration, d.Webhooks, d.Logger)
		}
	}
	if d.Webhooks != nil && d.Auth != nil {
		webhooks.Routes(v1, d.Webhooks, d.Auth, d.Logger)
	}
	if d.Support != nil && d.Auth != nil {
		support.Routes(v1, d.Support, d.Auth)
	}
	if d.Support != nil && d.SupportPlatformAuth != nil {
		support.PlatformRoutes(app.Group("/platform/v1"), d.Support, d.SupportPlatformAuth)
	}
	if d.Platform != nil {
		platform.Routes(app.Group("/platform/v1"), d.Platform)
	}
	if d.Fraud != nil && d.Auth != nil {
		fraud.Routes(v1, d.Fraud, d.Auth, d.Logger)
	}
	if d.Invoice != nil && d.Auth != nil {
		invoice.Routes(v1, d.Invoice, d.Auth)
	}
	if d.Recon != nil && d.Auth != nil {
		recon.Routes(v1, d.Recon, d.Auth)
	}
	if d.VendorOrders != nil && d.Auth != nil {
		vendorbuy.Routes(v1, d.VendorOrders, d.Auth)
	}
	if d.Backup != nil && d.Auth != nil {
		backup.Routes(v1, d.Backup, d.Auth, d.Logger)
	}
	return app, nil
}

func trustProxyConfig(proxies []string) fiber.TrustProxyConfig {
	if len(proxies) == 0 {
		return fiber.TrustProxyConfig{Loopback: true, Private: true}
	}
	return fiber.TrustProxyConfig{Proxies: proxies}
}

func health(c fiber.Ctx) error {
	return c.JSON(fiber.Map{"status": "ok"})
}

func version(c fiber.Ctx) error {
	return c.JSON(fiber.Map{"version": Version, "commit": Commit, "built_at": BuildTime})
}

func ready(d Deps) fiber.Handler {
	return func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(c.Context(), 2*time.Second)
		defer cancel()
		checks := fiber.Map{}
		ok := true
		if err := d.DB.Ping(ctx); err != nil {
			checks["database"] = "down"
			ok = false
		} else {
			checks["database"] = "up"
		}
		// The cache is optional: the resolver falls back to the database, so it never fails readiness.
		if d.Redis != nil {
			if err := d.Redis.Ping(ctx); err != nil {
				checks["cache"] = "degraded"
			} else {
				checks["cache"] = "up"
			}
		}
		status, label := fiber.StatusOK, "ready"
		if !ok {
			status, label = fiber.StatusServiceUnavailable, "not_ready"
		}
		return c.Status(status).JSON(fiber.Map{"status": label, "checks": checks})
	}
}

// currentTenant returns the public view of the tenant. Only the public uuid is exposed.
func currentTenant(c fiber.Ctx) error {
	t, ok := tenancy.FromContext(c.Context())
	if !ok {
		return httpx.Error(c, fiber.StatusInternalServerError, "no_tenant", "tenant missing")
	}
	return c.JSON(t)
}

func errorHandler(log *slog.Logger) fiber.ErrorHandler {
	return func(c fiber.Ctx, err error) error {
		var fe *fiber.Error
		if errors.As(err, &fe) {
			return httpx.Error(c, fe.Code, "http_error", fe.Message)
		}
		log.ErrorContext(c.Context(), "unhandled error", "error", err, "path", c.Path())
		return httpx.Error(c, fiber.StatusInternalServerError, "internal", "internal error")
	}
}

func recoverer(log *slog.Logger) fiber.Handler {
	return func(c fiber.Ctx) (err error) {
		defer func() {
			if r := recover(); r != nil {
				log.ErrorContext(c.Context(), "panic", "panic", r, "path", c.Path())
				err = httpx.Error(c, fiber.StatusInternalServerError, "internal", "internal error")
			}
		}()
		return c.Next()
	}
}

// requestID gives every request a fresh id, returns it in the X-Request-ID header and stores it in the context, where
// the access log and the change log read it. A client's own X-Request-ID is not trusted: the id lands in the audit
// history, so the server makes it. Requests start as anonymous; RequireAuth replaces the actor once it knows the
// caller.
func requestID() fiber.Handler {
	return func(c fiber.Ctx) error {
		id, err := uuid.NewV7()
		if err != nil {
			id = uuid.New()
		}
		c.Set(fiber.HeaderXRequestID, id.String())
		ctx := db.WithRequestID(c.Context(), id.String())
		ctx = db.WithActor(ctx, db.Actor{Kind: db.ActorAnonymous})
		c.SetContext(ctx)
		return c.Next()
	}
}

func accessLog(log *slog.Logger) fiber.Handler {
	return func(c fiber.Ctx) error {
		start := time.Now()
		err := c.Next()
		rid, _ := db.RequestIDFrom(c.Context())
		log.InfoContext(c.Context(), "request", "request_id", rid,
			"method", c.Method(), "path", c.Path(), "status", answeredStatus(c, err),
			"duration_ms", time.Since(start).Milliseconds())
		return err
	}
}

// answeredStatus is the status the client gets, for middleware that looks once c.Next has returned err. The app's
// error handler writes that response only afterwards, so until then the response still says 200.
func answeredStatus(c fiber.Ctx, err error) int {
	if err == nil {
		return c.Response().StatusCode()
	}
	var fe *fiber.Error
	if errors.As(err, &fe) {
		return fe.Code
	}
	return fiber.StatusInternalServerError
}

// tlsAsk answers 200 when the domain is a verified domain of a tenant and 404 otherwise. A suspended or lapsed
// tenant keeps its certificate, so status is not checked here.
func tlsAsk(d Deps) fiber.Handler {
	return func(c fiber.Ctx) error {
		if !validAskToken(c, d.TLSAskToken) {
			return c.SendStatus(fiber.StatusNotFound) // indistinguishable from a missing route
		}
		domain := c.Query("domain")
		if domain == "" {
			return httpx.Error(c, fiber.StatusBadRequest, "domain_required", "domain is required")
		}
		if _, err := d.Resolver.Resolve(c.Context(), domain); err != nil {
			if errors.Is(err, tenancy.ErrNotFound) {
				return c.SendStatus(fiber.StatusNotFound)
			}
			d.Logger.ErrorContext(c.Context(), "tls ask failed", "error", err)
			return c.SendStatus(fiber.StatusServiceUnavailable)
		}
		return c.SendStatus(fiber.StatusOK)
	}
}

// validAskToken accepts the secret in the X-Internal-Token header or the token query parameter. The query form
// exists because the proxy's ask setting is a plain URL and cannot add headers. Access logs record the path only,
// never the query.
func validAskToken(c fiber.Ctx, want string) bool {
	got := c.Get("X-Internal-Token")
	if got == "" {
		got = c.Query("token")
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}
