package auth

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
)

// Longest values a customer profile takes, in characters.
const (
	maxProfileName    = 100
	maxProfileAddress = 500
	maxProfileEmail   = 254
)

// CustomerProfile is what a customer tells the shop about themselves. The name and address are printed on the
// invoices issued from then on; invoices already issued keep what they were issued with. KYC compares the name with the
// PAN holder's, so a verified customer's name stays as it is.
type CustomerProfile struct {
	FirstName string `json:"first_name"`
	LastName  string `json:"last_name"`
	Address   string `json:"address"`
	Email     string `json:"email"`
}

// errBadProfile wraps what is wrong with a profile. The text names the field, never the value.
var errBadProfile = errors.New("auth: bad profile")

// errNameLocked: KYC verified the name on file.
var errNameLocked = errors.New("auth: the name was verified and cannot be changed")

// clean joins runs of white space, line breaks included, into one space.
func clean(s string) string { return strings.Join(strings.Fields(s), " ") }

// normalize trims the values and checks them.
func (p CustomerProfile) normalize() (CustomerProfile, error) {
	p = CustomerProfile{FirstName: clean(p.FirstName), LastName: clean(p.LastName), Address: clean(p.Address), Email: strings.TrimSpace(p.Email)}
	for _, f := range []struct {
		name, value string
		max         int
	}{
		{"first_name", p.FirstName, maxProfileName}, {"last_name", p.LastName, maxProfileName},
		{"address", p.Address, maxProfileAddress}, {"email", p.Email, maxProfileEmail},
	} {
		if !utf8.ValidString(f.value) || utf8.RuneCountInString(f.value) > f.max || strings.ContainsFunc(f.value, unicode.IsControl) {
			return p, fmt.Errorf("%w: %s must be up to %d characters of text", errBadProfile, f.name, f.max)
		}
	}
	if p.FirstName == "" {
		return p, fmt.Errorf("%w: first_name is required", errBadProfile)
	}
	if p.Email != "" {
		if a, err := mail.ParseAddress(p.Email); err != nil || a.Address != p.Email {
			return p, fmt.Errorf("%w: email is not an email address", errBadProfile)
		}
	}
	return p, nil
}

// customerProfile reads the profile of a customer of the tenant in ctx.
func (s *Service) customerProfile(ctx context.Context, customerID int64) (CustomerProfile, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return CustomerProfile{}, db.ErrNoTenant
	}
	var out CustomerProfile
	err := s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r, err := authdb.New(tx).GetCustomerProfile(ctx, authdb.GetCustomerProfileParams{TenantID: tenantID, ID: customerID})
		out = CustomerProfile{FirstName: r.FirstName, LastName: r.LastName, Address: r.Address, Email: r.Email}
		return err
	})
	if err != nil {
		return CustomerProfile{}, fmt.Errorf("auth: customer profile: %w", err)
	}
	return out, nil
}

// setCustomerProfile replaces the profile of a customer. The change log records the write.
func (s *Service) setCustomerProfile(ctx context.Context, customerID int64, p CustomerProfile) (CustomerProfile, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return CustomerProfile{}, db.ErrNoTenant
	}
	p, err := p.normalize()
	if err != nil {
		return CustomerProfile{}, err
	}
	err = s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		was, err := authdb.New(tx).LockCustomerName(ctx, authdb.LockCustomerNameParams{TenantID: tenantID, ID: customerID})
		if err != nil {
			return err
		}
		// A customer verified with no first name on file (before names were compared) may still give one.
		if was.Verified && was.FirstName != "" && (clean(was.FirstName) != p.FirstName || clean(was.LastName) != p.LastName) {
			return errNameLocked
		}
		n, err := authdb.New(tx).UpdateCustomerProfile(ctx, authdb.UpdateCustomerProfileParams{TenantID: tenantID, ID: customerID,
			FirstName: p.FirstName, LastName: p.LastName, Address: p.Address, Email: p.Email})
		if err == nil && n != 1 {
			err = pgx.ErrNoRows
		}
		return err
	})
	if err != nil {
		return CustomerProfile{}, fmt.Errorf("auth: save customer profile: %w", err)
	}
	return p, nil
}

// registerProfile mounts the signed in customer's own profile.
//
//	GET /profile   name, address and email; empty strings until the customer gave them
//	PUT /profile   replace them; first_name is required, and after KYC the names must stay as they are
func registerProfile(r fiber.Router, s *Service) {
	g := r.Group("/profile", s.RequireAuth(), s.RequireCustomer())
	g.Get("", s.getCustomerProfile)
	g.Put("", s.putCustomerProfile)
}

func (s *Service) getCustomerProfile(c fiber.Ctx) error {
	p, _ := PrincipalFrom(c.Context())
	out, err := s.customerProfile(c.Context(), p.CustomerID)
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(out)
}

func (s *Service) putCustomerProfile(c fiber.Ctx) error {
	var in CustomerProfile
	if c.Bind().JSON(&in) != nil {
		return httpx.Error(c, fiber.StatusBadRequest, "bad_body", "the body is not valid JSON")
	}
	p, _ := PrincipalFrom(c.Context())
	out, err := s.setCustomerProfile(c.Context(), p.CustomerID, in)
	if errors.Is(err, errBadProfile) {
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", err.Error())
	}
	if errors.Is(err, errNameLocked) {
		return httpx.Error(c, fiber.StatusConflict, "name_locked", "your name was verified with your PAN and cannot be changed")
	}
	if err != nil {
		return s.fail(c, err)
	}
	return c.JSON(out)
}
