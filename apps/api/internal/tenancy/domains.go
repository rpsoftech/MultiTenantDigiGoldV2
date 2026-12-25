package tenancy

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy/tenancydb"
)

// MaxNameLength is the longest shop name, in characters.
const MaxNameLength = 100

var (
	// ErrDomainTaken means another tenant has the domain.
	ErrDomainTaken = errors.New("tenancy: domain taken")
	// ErrNoDomain means the tenant does not have the domain.
	ErrNoDomain = errors.New("tenancy: the tenant has no such domain")
	// ErrNotVerified means the domain has not been shown to point to the platform.
	ErrNotVerified = errors.New("tenancy: domain not verified")
	// ErrLastDomain means the domain is the only one of the tenant.
	ErrLastDomain = errors.New("tenancy: the last domain cannot be removed")
	// ErrPrimaryDomain means the domain is the primary one.
	ErrPrimaryDomain = errors.New("tenancy: the primary domain cannot be removed")
)

// ParseName returns a shop name as it is stored. ok is false when it is empty, longer than MaxNameLength or holds
// control characters.
func ParseName(name string) (string, bool) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > MaxNameLength ||
		strings.ContainsFunc(name, unicode.IsControl) {
		return "", false
	}
	return name, true
}

// Domain is one domain of a tenant.
type Domain struct {
	Name       string
	Primary    bool
	VerifiedAt *time.Time // nil: added and not yet checked, so it serves nothing
}

// Domains returns the domains of the tenant of the context (db.WithTenantID), the primary one first.
func (s PGStore) Domains(ctx context.Context) ([]Domain, error) {
	id, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	out := []Domain{}
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tenancydb.New(tx).ListTenantDomains(ctx, id)
		if err != nil {
			return err
		}
		for _, r := range rows {
			out = append(out, Domain{Name: r.Domain, Primary: r.IsPrimary, VerifiedAt: r.VerifiedAt})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("tenancy: list domains: %w", err)
	}
	return out, nil
}

// PrimaryDomain returns the domain that links to the shop of tx use. tx must be scoped to the tenant.
func PrimaryDomain(ctx context.Context, tx pgx.Tx) (string, error) {
	id, ok := db.TenantID(ctx)
	if !ok {
		return "", db.ErrNoTenant
	}
	d, err := tenancydb.New(tx).GetPrimaryDomain(ctx, id)
	if err != nil {
		return "", fmt.Errorf("tenancy: primary domain: %w", err)
	}
	return d, nil
}

// The changes below run in tx, which must be scoped to the tenant (db.WithTenantID), so the caller can audit them in
// the same transaction. The caller drops the tenant from the Resolver's cache after the commit.

// AddDomain adds a domain that is not yet verified. domain must come from ParseDomain. added is false when the tenant
// already has it, and ErrDomainTaken means another tenant does, also when both ask at the same time.
func AddDomain(ctx context.Context, tx pgx.Tx, domain string) (added bool, err error) {
	id, ok := db.TenantID(ctx)
	if !ok {
		return false, db.ErrNoTenant
	}
	q := tenancydb.New(tx)
	n, err := q.InsertUnverifiedDomain(ctx, tenancydb.InsertUnverifiedDomainParams{TenantID: id, Domain: domain})
	if err != nil {
		return false, fmt.Errorf("tenancy: add domain: %w", err)
	}
	if n == 1 {
		return true, nil
	}
	rows, err := q.ListTenantDomains(ctx, id)
	if err != nil {
		return false, fmt.Errorf("tenancy: add domain: %w", err)
	}
	if slices.ContainsFunc(rows, func(r tenancydb.ListTenantDomainsRow) bool { return r.Domain == domain }) {
		return false, nil
	}
	return false, ErrDomainTaken
}

// VerifyDomain marks a domain of the tenant as verified. changed is false when it already was, or is not there.
func VerifyDomain(ctx context.Context, tx pgx.Tx, domain string, now time.Time) (changed bool, err error) {
	id, ok := db.TenantID(ctx)
	if !ok {
		return false, db.ErrNoTenant
	}
	n, err := tenancydb.New(tx).SetDomainVerified(ctx, tenancydb.SetDomainVerifiedParams{TenantID: id, Domain: domain, Now: now})
	if err != nil {
		return false, fmt.Errorf("tenancy: verify domain: %w", err)
	}
	return n == 1, nil
}

// lockDomains locks the tenant's domains and returns them with the one named.
func lockDomains(ctx context.Context, q *tenancydb.Queries, id int64, domain string) ([]tenancydb.LockTenantDomainsRow, tenancydb.LockTenantDomainsRow, error) {
	rows, err := q.LockTenantDomains(ctx, id)
	if err != nil {
		return nil, tenancydb.LockTenantDomainsRow{}, fmt.Errorf("tenancy: lock domains: %w", err)
	}
	i := slices.IndexFunc(rows, func(r tenancydb.LockTenantDomainsRow) bool { return r.Domain == domain })
	if i < 0 {
		return nil, tenancydb.LockTenantDomainsRow{}, ErrNoDomain
	}
	return rows, rows[i], nil
}

// MakePrimary makes a verified domain the primary one. previous is the one that was. changed is false when the domain
// already is primary.
func MakePrimary(ctx context.Context, tx pgx.Tx, domain string) (previous string, changed bool, err error) {
	id, ok := db.TenantID(ctx)
	if !ok {
		return "", false, db.ErrNoTenant
	}
	q := tenancydb.New(tx)
	rows, target, err := lockDomains(ctx, q, id, domain)
	if err != nil {
		return "", false, err
	}
	if target.VerifiedAt == nil {
		return "", false, ErrNotVerified
	}
	if target.IsPrimary {
		return domain, false, nil
	}
	for _, r := range rows {
		if r.IsPrimary {
			previous = r.Domain
		}
	}
	if err := q.SetPrimaryDomain(ctx, tenancydb.SetPrimaryDomainParams{TenantID: id, Domain: domain}); err != nil {
		return "", false, fmt.Errorf("tenancy: set primary domain: %w", err)
	}
	return previous, true, nil
}

// RemoveDomain removes a domain that is neither the only one nor the primary one.
func RemoveDomain(ctx context.Context, tx pgx.Tx, domain string) error {
	id, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	q := tenancydb.New(tx)
	rows, target, err := lockDomains(ctx, q, id, domain)
	switch {
	case err != nil:
		return err
	case len(rows) == 1:
		return ErrLastDomain
	case target.IsPrimary:
		return ErrPrimaryDomain
	}
	if err := q.DeleteDomain(ctx, tenancydb.DeleteDomainParams{TenantID: id, Domain: domain}); err != nil {
		return fmt.Errorf("tenancy: remove domain: %w", err)
	}
	return nil
}

// Rename sets the shop name. name must come from ParseName. changed is false when it is the name already.
func Rename(ctx context.Context, tx pgx.Tx, name string) (changed bool, err error) {
	id, ok := db.TenantID(ctx)
	if !ok {
		return false, db.ErrNoTenant
	}
	n, err := tenancydb.New(tx).SetTenantName(ctx, tenancydb.SetTenantNameParams{ID: id, Name: name})
	if err != nil {
		return false, fmt.Errorf("tenancy: rename: %w", err)
	}
	return n == 1, nil
}
