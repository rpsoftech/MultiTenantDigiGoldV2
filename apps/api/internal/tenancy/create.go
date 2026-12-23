package tenancy

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy/tenancydb"
)

// ErrInvalidDomain means a value cannot be the domain of a tenant.
var ErrInvalidDomain = errors.New("tenancy: invalid domain")

// ParseDomain returns domain in the form requests are matched against (NormalizeHost), or ErrInvalidDomain when it
// is not a host name of at least two labels. URLs, paths, wildcards, IP addresses and non-ASCII names are refused:
// an international domain is given in its punycode form.
func ParseDomain(domain string) (string, error) {
	d := NormalizeHost(domain)
	labels := strings.Split(d, ".")
	if len(d) > 253 || len(labels) < 2 {
		return "", ErrInvalidDomain
	}
	for _, l := range labels {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' ||
			strings.Trim(l, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
			return "", ErrInvalidDomain
		}
	}
	// No top level domain is all digits, an IPv4 address ends in one.
	if strings.Trim(labels[len(labels)-1], "0123456789") == "" {
		return "", ErrInvalidDomain
	}
	return d, nil
}

// NextID reserves the internal id of a new tenant. Row-level security only accepts rows of the tenant named by the
// transaction, so the id has to be known before the transaction that creates the tenant starts.
func (s PGStore) NextID(ctx context.Context) (int64, error) {
	var id int64
	err := s.Pool.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		id, err = tenancydb.New(tx).NextTenantID(ctx)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("tenancy: reserve tenant id: %w", err)
	}
	return id, nil
}

// Create inserts an active tenant and its primary domain in tx, which must be scoped to the id NextID returned
// (db.WithTenantID). domain must come from ParseDomain. It returns the public uuid.
func Create(ctx context.Context, tx pgx.Tx, name, domain string) (string, error) {
	id, ok := db.TenantID(ctx)
	if !ok {
		return "", db.ErrNoTenant
	}
	q := tenancydb.New(tx)
	uuid, err := q.InsertTenant(ctx, tenancydb.InsertTenantParams{ID: id, Name: name})
	if err != nil {
		return "", fmt.Errorf("tenancy: insert tenant: %w", err)
	}
	if err := q.InsertPrimaryDomain(ctx, tenancydb.InsertPrimaryDomainParams{TenantID: id, Domain: domain}); err != nil {
		return "", fmt.Errorf("tenancy: insert domain: %w", err)
	}
	return uuid, nil
}
