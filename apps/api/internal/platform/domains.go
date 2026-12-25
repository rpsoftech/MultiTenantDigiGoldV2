package platform

// The shop name and domains of a tenant after onboarding. A domain is added, verified by a DNS lookup and then made
// primary or removed. Every change is god only, needs a fresh authenticator code (a domain decides where password
// reset links go) and is audited.

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

type domainJSON struct {
	Domain     string     `json:"domain"`
	Primary    bool       `json:"primary"`
	VerifiedAt *time.Time `json:"verified_at"`
}

// respond answers with one tenant and the state of its domains.
func (s *Service) respond(c fiber.Ctx, status int, t tenancy.Record) error {
	domains, err := s.Tenants.Domains(db.WithTenantID(c.Context(), t.ID))
	if err != nil {
		return s.fail(c, err)
	}
	out := toJSON(t)
	for _, d := range domains {
		out.DomainRecords = append(out.DomainRecords, domainJSON{Domain: d.Name, Primary: d.Primary, VerifiedAt: d.VerifiedAt})
	}
	return c.Status(status).JSON(out)
}

// errUnchanged rolls a change back that had nothing to do, so no audit row is written.
var errUnchanged = errors.New("platform: nothing to change")

// apply is change for a change that may be a repeat. domain is one the tenant's list does not hold yet, or empty. The
// cache is dropped for a repeat too, which mends an earlier one that failed.
func (s *Service) apply(c fiber.Ctx, t tenancy.Record, action string, detail map[string]any, domain string,
	fn func(ctx context.Context, tx pgx.Tx) error) error {
	if domain != "" {
		t.Domains = append(slices.Clone(t.Domains), domain)
	}
	err := s.change(c.Context(), t, action, detail, c.IP(), fn)
	if errors.Is(err, errUnchanged) {
		s.invalidate(c.Context(), t.Domains)
		return nil
	}
	return err
}

func (s *Service) rename(c fiber.Ctx) error {
	var in struct {
		Name string `json:"name"`
	}
	if c.Bind().JSON(&in) != nil {
		return txhttp.BadBody(c)
	}
	name, ok := tenancy.ParseName(in.Name)
	if !ok {
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "the name must be 1 to 100 characters of plain text")
	}
	t := recordFrom(c)
	err := s.apply(c, t, "tenant_renamed", map[string]any{"from": t.Name, "to": name}, "", func(ctx context.Context, tx pgx.Tx) error {
		changed, err := tenancy.Rename(ctx, tx, name)
		if err == nil && !changed {
			return errUnchanged
		}
		return err
	})
	if err != nil {
		return s.fail(c, err)
	}
	return s.answer(c, fiber.StatusOK, t.UUID)
}

func (s *Service) addDomain(c fiber.Ctx) error {
	var in struct {
		Domain string `json:"domain"`
	}
	if c.Bind().JSON(&in) != nil || in.Domain == "" {
		return txhttp.BadBody(c)
	}
	domain, err := tenancy.ParseDomain(in.Domain)
	if err != nil {
		return s.fail(c, err)
	}
	if s.Domains.Reserved(domain) {
		return platformDomain(c)
	}
	t := recordFrom(c)
	status := fiber.StatusOK
	err = s.apply(c, t, "tenant_domain_added", map[string]any{"domain": domain}, domain, func(ctx context.Context, tx pgx.Tx) error {
		added, err := tenancy.AddDomain(ctx, tx, domain)
		switch {
		case err != nil:
			return err
		case !added:
			return errUnchanged
		}
		status = fiber.StatusCreated
		return nil
	})
	if err != nil {
		return s.fail(c, err)
	}
	return s.answer(c, status, t.UUID)
}

func (s *Service) verifyDomain(c fiber.Ctx) error {
	domain := tenancy.NormalizeHost(c.Params("domain"))
	t := recordFrom(c)
	domains, err := s.Tenants.Domains(c.Context())
	if err != nil {
		return s.fail(c, err)
	}
	i := slices.IndexFunc(domains, func(d tenancy.Domain) bool { return d.Name == domain })
	if i < 0 {
		return s.fail(c, tenancy.ErrNoDomain)
	}
	if domains[i].VerifiedAt != nil {
		s.invalidate(c.Context(), []string{domain})
		return s.answer(c, fiber.StatusOK, t.UUID)
	}
	// The lookup is a network call: it happens before the transaction, never inside it.
	if err := s.Domains.Verify(c.Context(), domain); err != nil {
		return s.fail(c, err)
	}
	err = s.apply(c, t, "tenant_domain_verified", map[string]any{"domain": domain}, "", func(ctx context.Context, tx pgx.Tx) error {
		changed, err := tenancy.VerifyDomain(ctx, tx, domain, s.now())
		if err == nil && !changed {
			return errUnchanged
		}
		return err
	})
	if err != nil {
		return s.fail(c, err)
	}
	return s.answer(c, fiber.StatusOK, t.UUID)
}

func (s *Service) primaryDomain(c fiber.Ctx) error {
	domain := tenancy.NormalizeHost(c.Params("domain"))
	t := recordFrom(c)
	detail := map[string]any{"to": domain}
	err := s.apply(c, t, "tenant_primary_domain_changed", detail, "", func(ctx context.Context, tx pgx.Tx) error {
		previous, changed, err := tenancy.MakePrimary(ctx, tx, domain)
		if err == nil && !changed {
			return errUnchanged
		}
		detail["from"] = previous
		return err
	})
	if err != nil {
		return s.fail(c, err)
	}
	return s.answer(c, fiber.StatusOK, t.UUID)
}

func (s *Service) removeDomain(c fiber.Ctx) error {
	domain := tenancy.NormalizeHost(c.Params("domain"))
	t := recordFrom(c)
	err := s.apply(c, t, "tenant_domain_removed", map[string]any{"domain": domain}, "", func(ctx context.Context, tx pgx.Tx) error {
		return tenancy.RemoveDomain(ctx, tx, domain)
	})
	if err != nil {
		return s.fail(c, err)
	}
	return s.answer(c, fiber.StatusOK, t.UUID)
}

func platformDomain(c fiber.Ctx) error {
	return httpx.Error(c, fiber.StatusConflict, "platform_domain", "this is the platform's own domain")
}

// domainFail answers the errors of the name and domain routes. handled is false for any other error.
func (s *Service) domainFail(c fiber.Ctx, err error) (handled bool, answer error) {
	switch {
	case errors.Is(err, tenancy.ErrInvalidDomain):
		return true, httpx.Error(c, fiber.StatusBadRequest, "bad_request", "invalid domain")
	case errors.Is(err, tenancy.ErrDomainTaken):
		return true, httpx.Error(c, fiber.StatusConflict, "domain_taken", "the domain already belongs to another tenant")
	case errors.Is(err, tenancy.ErrNoDomain):
		return true, txhttp.NotFound(c)
	case errors.Is(err, tenancy.ErrNotVerified):
		return true, httpx.Error(c, fiber.StatusConflict, "domain_not_verified", "verify the domain first")
	case errors.Is(err, tenancy.ErrLastDomain):
		return true, httpx.Error(c, fiber.StatusConflict, "last_domain", "the last domain cannot be removed")
	case errors.Is(err, tenancy.ErrPrimaryDomain):
		return true, httpx.Error(c, fiber.StatusConflict, "primary_domain", "make another domain primary first")
	case errors.Is(err, tenancy.ErrNotPointing):
		return true, httpx.Error(c, fiber.StatusConflict, "domain_not_pointing", "the domain does not point to the platform yet")
	case errors.Is(err, tenancy.ErrLookupFailed):
		s.Log.WarnContext(c.Context(), "domain lookup failed", "error", err)
		return true, httpx.Error(c, fiber.StatusServiceUnavailable, "dns_unavailable", "the domain could not be looked up, try again shortly")
	case errors.Is(err, tenancy.ErrNoTarget):
		s.Log.ErrorContext(c.Context(), "domains cannot be verified: set DOMAIN_TARGETS or PLATFORM_DOMAIN")
		return true, httpx.Error(c, fiber.StatusServiceUnavailable, "verification_unavailable", "domain verification is not set up")
	}
	return false, nil
}
