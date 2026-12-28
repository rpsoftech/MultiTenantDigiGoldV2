package auth

// The shop's read side of its customers: the list, one customer, and the separate call that shows a full phone number.

import (
	"context"
	"errors"
	"fmt"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/paging"
)

// errBadFilter is a filter of the customer list that names no known value.
var errBadFilter = errors.New("auth: bad customer filter")

// MaskPhone keeps the last four digits of a phone number.
func MaskPhone(p string) string { return maskPhone(p) }

// PhoneFor is a customer's number as the staff member may read it in the shop's working lists and exports: in full for
// the owner and the counter staff, who call customers, and masked for everyone else.
func PhoneFor(p Principal, phone string) string {
	if p.Type == SubjectStaff && (p.Role == RoleOwner || p.Role == RoleCounterStaff) {
		return phone
	}
	return maskPhone(phone)
}

// CustomerID finds a customer of the transaction's tenant by public uuid, for another module that reads what it holds
// about them. Anything that is no customer of the shop is ErrCustomerNotFound.
func CustomerID(ctx context.Context, tx pgx.Tx, customerUUID string) (int64, error) {
	c, err := customerByUUID(ctx, tx, customerUUID)
	return c.ID, err
}

func customerByUUID(ctx context.Context, tx pgx.Tx, customerUUID string) (authdb.GetCustomerByUUIDRow, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return authdb.GetCustomerByUUIDRow{}, db.ErrNoTenant
	}
	if !validUUID(customerUUID) {
		return authdb.GetCustomerByUUIDRow{}, ErrCustomerNotFound
	}
	c, err := authdb.New(tx).GetCustomerByUUID(ctx, authdb.GetCustomerByUUIDParams{TenantID: tenantID, CustomerUuid: customerUUID})
	if errors.Is(err, pgx.ErrNoRows) {
		return c, ErrCustomerNotFound
	}
	if err != nil {
		return c, fmt.Errorf("auth: customer: %w", err)
	}
	return c, nil
}

// CustomerFilter selects customers. Empty fields match everyone. From and To are IST dates of joining.
type CustomerFilter struct {
	Name    string `json:"name"`
	Phone   string `json:"phone"`
	KYCTier string `json:"kyc_tier"`
	From    string `json:"joined_from"`
	To      string `json:"joined_to"`
	Cursor  string `json:"cursor"`
	Limit   int    `json:"limit"`
}

// ListedCustomer is one row of the list. The phone number is masked for every role.
type ListedCustomer struct {
	UUID        string    `json:"uuid"`
	Name        string    `json:"name"` // empty until the customer gave one
	PhoneMasked string    `json:"phone_masked"`
	KYCTier     string    `json:"kyc_tier"`
	JoinedAt    time.Time `json:"joined_at"`
}

// CustomerPage is a page of the list, newest first. NextCursor is empty on the last page.
type CustomerPage struct {
	Items      []ListedCustomer `json:"items"`
	NextCursor string           `json:"next_cursor,omitempty"`
}

func readsCustomers(p Principal) bool {
	return p.Type == SubjectStaff && (p.Role == RoleOwner || p.Role == RoleAccountant)
}

// ListCustomers lists the shop's customers for the owner and the accountant. A phone filter is an exact lookup, which
// would let someone try numbers against a masked one, so it counts towards the same limit as the counter's search and
// is audited the same way.
func (s *Service) ListCustomers(ctx context.Context, p Principal, f CustomerFilter, m Meta) (CustomerPage, error) {
	if !readsCustomers(p) {
		return CustomerPage{}, ErrForbidden
	}
	name := clean(f.Name)
	if !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxProfileName {
		return CustomerPage{}, fmt.Errorf("%w: name", errBadFilter)
	}
	phone := ""
	if f.Phone != "" {
		var ok bool
		if phone, ok = NormalizePhone(f.Phone); !ok {
			return CustomerPage{}, ErrInvalidPhone
		}
	}
	switch f.KYCTier {
	case "", "none", "full":
	default:
		return CustomerPage{}, fmt.Errorf("%w: kyc_tier", errBadFilter)
	}
	since, until, err := paging.Days(f.From, f.To)
	if err != nil {
		return CustomerPage{}, err
	}
	after, err := paging.Parse(f.Cursor)
	if err != nil {
		return CustomerPage{}, err
	}
	limit := paging.Limit(f.Limit)
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return CustomerPage{}, db.ErrNoTenant
	}
	page := CustomerPage{Items: []ListedCustomer{}}
	var refused error // returned after the commit, so the audit row of a refusal is kept
	err = s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		now := s.Now()
		entry := audit.Entry{ActorType: SubjectStaff, ActorID: p.StaffID, Action: "customer_search", IP: m.IP,
			Detail: map[string]any{"phone": maskPhone(phone)}}
		if phone != "" {
			wait, limited, err := s.limited(ctx, tx, tenantID, now, "customer_search", p.SubjectUUID, s.cfg.CustomerSearchPerStaff)
			if err != nil {
				return err
			}
			if limited {
				refused = &RateLimitedError{RetryAfter: wait}
				entry.Action = "customer_search_blocked"
				return audit.Append(ctx, tx, tenantID, now, entry)
			}
			if err := s.addEvent(ctx, tx, tenantID, now, "customer_search", p.SubjectUUID); err != nil {
				return err
			}
		}
		rows, err := authdb.New(tx).ListCustomers(ctx, authdb.ListCustomersParams{TenantID: tenantID, Name: name, Phone: phone,
			KycTier: f.KYCTier, Since: since, Until: until, AfterAt: after.At, AfterUuid: after.UUID, MaxRows: int32(limit + 1)})
		if err != nil {
			return fmt.Errorf("auth: list customers: %w", err)
		}
		rows, page.NextCursor = paging.Cut(rows, limit, func(r authdb.ListCustomersRow) paging.Position {
			return paging.Position{At: r.CreatedAt, UUID: r.Uuid}
		})
		for _, r := range rows {
			page.Items = append(page.Items, ListedCustomer{UUID: r.Uuid, Name: r.Name, PhoneMasked: maskPhone(r.Phone),
				KYCTier: r.KycTier, JoinedAt: r.CreatedAt})
		}
		if phone == "" {
			return nil
		}
		// As at the counter: the row names the customer the number belongs to.
		if len(rows) > 0 {
			entry.Entity, entry.EntityID = "customer", rows[0].ID
		}
		entry.Detail["found"] = len(rows) > 0
		return audit.Append(ctx, tx, tenantID, now, entry)
	})
	if err != nil {
		return CustomerPage{}, err
	}
	return page, refused
}

// CustomerView is one customer as the shop's page shows them. The email and address are for the owner only.
type CustomerView struct {
	ListedCustomer
	KYCVerifiedAt *time.Time `json:"kyc_verified_at,omitempty"`
	Email         string     `json:"email,omitempty"`
	Address       string     `json:"address,omitempty"`
}

// ViewCustomer reads one customer for the owner or the accountant.
func (s *Service) ViewCustomer(ctx context.Context, p Principal, customerUUID string) (CustomerView, error) {
	if !readsCustomers(p) {
		return CustomerView{}, ErrForbidden
	}
	var out CustomerView
	err := s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		c, err := customerByUUID(ctx, tx, customerUUID)
		if err != nil {
			return err
		}
		out = CustomerView{ListedCustomer: ListedCustomer{UUID: c.Uuid, Name: c.Name, PhoneMasked: maskPhone(c.Phone),
			KYCTier: c.KycTier, JoinedAt: c.CreatedAt}, KYCVerifiedAt: c.KycVerifiedAt}
		if p.Role == RoleOwner {
			out.Email, out.Address = c.Email, c.Address
		}
		return nil
	})
	return out, err
}

// CustomerPhone returns a customer's full phone number to the owner, and records that in the same transaction: no
// number is shown without its audit row. A platform user acting as the shop is refused, they are not the owner.
func (s *Service) CustomerPhone(ctx context.Context, p Principal, customerUUID string, m Meta) (string, error) {
	if p.Type != SubjectStaff || p.Role != RoleOwner || p.Impersonation != nil {
		return "", ErrForbidden
	}
	if err := CheckNotImpersonating(ctx); err != nil {
		return "", err
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return "", db.ErrNoTenant
	}
	var phone string
	err := s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		c, err := customerByUUID(ctx, tx, customerUUID)
		if err != nil {
			return err
		}
		phone = c.Phone
		return audit.Append(ctx, tx, tenantID, s.Now(), audit.Entry{ActorType: SubjectStaff, ActorID: p.StaffID,
			Action: "customer_phone_viewed", Entity: "customer", EntityID: c.ID, IP: m.IP})
	})
	if err != nil {
		return "", err
	}
	return phone, nil
}

// registerCustomerList mounts the shop's customer list and page on the tenant scoped /v1 router.
//
//	POST /admin/customers/list         a page of customers with filters (owner, accountant)
//	GET  /admin/customers/:uuid        one customer (owner, accountant)
//	POST /admin/customers/:uuid/phone  the full phone number, audited (owner)
//
// The list is a POST so that a name or a number in a filter stays out of URLs and access logs.
func registerCustomerList(r fiber.Router, s *Service) {
	signedIn, reader := s.RequireAuth(), s.RequireRole(RoleOwner, RoleAccountant)
	fail := func(c fiber.Ctx, err error) error {
		switch {
		case errors.Is(err, ErrCustomerNotFound):
			return httpx.Error(c, fiber.StatusNotFound, "customer_not_found", "customer not found")
		case errors.Is(err, errBadFilter), errors.Is(err, paging.ErrDates):
			return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "a filter is not valid")
		case errors.Is(err, paging.ErrCursor):
			return httpx.Error(c, fiber.StatusBadRequest, "bad_cursor", "cursor is not valid")
		}
		return s.fail(c, err)
	}
	r.Post("/admin/customers/list", signedIn, reader, func(c fiber.Ctx) error {
		var in CustomerFilter
		if len(c.Body()) > 0 && c.Bind().JSON(&in) != nil {
			return bad(c)
		}
		p, _ := PrincipalFrom(c.Context())
		page, err := s.ListCustomers(c.Context(), p, in, meta(c))
		if err != nil {
			return fail(c, err)
		}
		noStore(c)
		return c.JSON(page)
	})
	r.Get("/admin/customers/:uuid", signedIn, reader, func(c fiber.Ctx) error {
		p, _ := PrincipalFrom(c.Context())
		view, err := s.ViewCustomer(c.Context(), p, c.Params("uuid"))
		if err != nil {
			return fail(c, err)
		}
		noStore(c)
		return c.JSON(view)
	})
	r.Post("/admin/customers/:uuid/phone", signedIn, s.RequireRole(RoleOwner), RefuseImpersonation, func(c fiber.Ctx) error {
		p, _ := PrincipalFrom(c.Context())
		phone, err := s.CustomerPhone(c.Context(), p, c.Params("uuid"), meta(c))
		if err != nil {
			return fail(c, err)
		}
		noStore(c)
		return c.JSON(fiber.Map{"phone": phone})
	})
}
