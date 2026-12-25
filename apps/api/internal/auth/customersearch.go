package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
)

// ErrCustomerNotFound means the shop has no customer with that phone number.
var ErrCustomerNotFound = errors.New("auth: customer not found")

// CustomerMatch is what staff see of a customer they looked up: enough to check who is at the counter, no more.
type CustomerMatch struct {
	UUID        string `json:"uuid"`
	NameMasked  string `json:"name_masked"` // empty until the customer gave a name
	PhoneMasked string `json:"phone_masked"`
	KYCTier     string `json:"kyc_tier"`
}

// SearchCustomer finds the shop's customer with exactly this phone number. Every lookup counts towards a limit per
// staff member, so numbers cannot be tried one after another, and is audited, found or not.
func (s *Service) SearchCustomer(ctx context.Context, p Principal, phoneIn string, m Meta) (CustomerMatch, error) {
	if p.Type != SubjectStaff || (p.Role != RoleOwner && p.Role != RoleCounterStaff) {
		return CustomerMatch{}, ErrForbidden
	}
	phone, ok := NormalizePhone(phoneIn)
	if !ok {
		return CustomerMatch{}, ErrInvalidPhone
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return CustomerMatch{}, db.ErrNoTenant
	}
	var out CustomerMatch
	var result error // returned after the commit, so the audit row of a refusal or a miss is kept
	err := s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.Now()
		entry := audit.Entry{ActorType: SubjectStaff, ActorID: p.StaffID, Action: "customer_search", IP: m.IP,
			Detail: map[string]any{"phone": maskPhone(phone)}}
		wait, limited, err := s.limited(ctx, tx, tenantID, now, "customer_search", p.SubjectUUID, s.cfg.CustomerSearchPerStaff)
		if err != nil {
			return err
		}
		if limited {
			result = &RateLimitedError{RetryAfter: wait}
			entry.Action = "customer_search_blocked"
			return audit.Append(ctx, tx, tenantID, now, entry)
		}
		if err := s.addEvent(ctx, tx, tenantID, now, "customer_search", p.SubjectUUID); err != nil {
			return err
		}
		c, err := authdb.New(tx).FindCustomerByPhone(ctx, authdb.FindCustomerByPhoneParams{TenantID: tenantID, Phone: phone})
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			result = ErrCustomerNotFound
		case err != nil:
			return fmt.Errorf("auth: find customer: %w", err)
		default:
			out = matchOfCustomer(c)
			entry.Entity, entry.EntityID = "customer", c.ID
		}
		entry.Detail["found"] = result == nil
		return audit.Append(ctx, tx, tenantID, now, entry)
	})
	if err != nil {
		return CustomerMatch{}, err
	}
	return out, result
}

// maskName keeps the first letter of every word of a name.
func maskName(name string) string {
	words := strings.Fields(name)
	for i, w := range words {
		first, _ := utf8.DecodeRuneInString(w)
		words[i] = string(first) + "***"
	}
	return strings.Join(words, " ")
}

// registerCustomerSearch mounts the counter's customer lookup on the tenant scoped /v1 router.
//
//	POST /admin/customers/search   find one customer by exact phone number (owner, counter staff)
//
// It is a POST so that the number stays out of URLs and access logs.
func registerCustomerSearch(r fiber.Router, s *Service) {
	// The roles are on the route, not on a group: a group would guard every other route under /admin/customers too.
	r.Post("/admin/customers/search", s.RequireAuth(), s.RequireRole(RoleOwner, RoleCounterStaff), func(c fiber.Ctx) error {
		var in struct {
			Phone string `json:"phone"`
		}
		if c.Bind().JSON(&in) != nil || in.Phone == "" {
			return bad(c)
		}
		p, _ := PrincipalFrom(c.Context())
		match, err := s.SearchCustomer(c.Context(), p, in.Phone, meta(c))
		if errors.Is(err, ErrCustomerNotFound) {
			return httpx.Error(c, fiber.StatusNotFound, "customer_not_found", "customer not found")
		}
		if err != nil {
			return s.fail(c, err)
		}
		noStore(c)
		return c.JSON(match)
	})
}
