package wiring

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
)

const maxTenantName = 100

var (
	// ErrInvalidTenantName means the shop name is empty, too long or holds control characters.
	ErrInvalidTenantName = errors.New("the name must be 1 to 100 characters of plain text")
	// ErrDomainTaken means the domain belongs to a tenant that was not created with this name and owner.
	ErrDomainTaken = errors.New("the domain already belongs to a tenant with another name or owner; nothing was changed")
)

// NewTenant is what CreateTenant needs.
type NewTenant struct {
	Name       string
	Domain     string
	OwnerEmail string
	// Plan is the billing model, empty for the default. A repeat does not change it.
	Plan string
}

// CreatedTenant describes the tenant after CreateTenant.
type CreatedTenant struct {
	TenantUUID  string
	Domain      string
	OwnerEmail  string
	OwnerActive bool
	// Existed is true when the tenant and its owner were there already, so nothing was written.
	Existed bool
}

// CreateTenant creates a tenant, its primary domain and its owner in one transaction, with an audit row. Running it
// again with the same values changes nothing and does not ask for the password, so an existing password is never
// overwritten. password is called only when something is about to be created.
func CreateTenant(ctx context.Context, pool *db.Pool, in NewTenant, password func() (string, error)) (CreatedTenant, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxTenantName ||
		strings.ContainsFunc(name, unicode.IsControl) {
		return CreatedTenant{}, ErrInvalidTenantName
	}
	domain, err := tenancy.ParseDomain(in.Domain)
	if err != nil {
		return CreatedTenant{}, err
	}
	email, err := auth.ParseStaffEmail(in.OwnerEmail)
	if err != nil {
		return CreatedTenant{}, err
	}
	store := tenancy.PGStore{Pool: pool}
	if out, found, err := existingTenant(ctx, pool, store, name, domain, email); found || err != nil {
		return out, err
	}

	plain, err := password()
	if err != nil {
		return CreatedTenant{}, err
	}
	hash, err := auth.HashPassword(plain)
	if err != nil {
		return CreatedTenant{}, err
	}
	id, err := store.NextID(ctx)
	if err != nil {
		return CreatedTenant{}, err
	}
	out := CreatedTenant{Domain: domain, OwnerEmail: email, OwnerActive: true}
	txCtx := db.WithTenantID(ctx, id)
	// From the platform API the change log already names the platform user. From the command line it is the system.
	if _, ok := db.OperatorFrom(ctx); !ok {
		txCtx = db.WithActor(txCtx, db.Actor{Kind: db.ActorSystem, Ref: "create-tenant"})
	}
	err = pool.WithTenantTx(txCtx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if out.TenantUUID, err = tenancy.Create(ctx, tx, name, domain); err != nil {
			return err
		}
		if in.Plan != "" {
			if err := tenancy.SetBilling(ctx, tx, in.Plan); err != nil {
				return err
			}
		}
		ownerUUID, err := auth.CreateStaff(ctx, tx, email, auth.RoleOwner, hash)
		if err != nil {
			return err
		}
		return audit.Append(ctx, tx, id, time.Now(), audit.Entry{
			ActorType: db.ActorSystem, Action: "tenant_created", Entity: "tenant", EntityID: id,
			Detail: map[string]any{"name": name, "domain": domain, "owner_uuid": ownerUUID, "plan": in.Plan},
		})
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		// Another run took the domain since the check above.
		if out, found, err := existingTenant(ctx, pool, store, name, domain, email); found || err != nil {
			return out, err
		}
	}
	if err != nil {
		return CreatedTenant{}, err
	}
	return out, nil
}

// existingTenant answers for a domain that is in use. found is false when nobody owns it.
func existingTenant(ctx context.Context, pool *db.Pool, store tenancy.PGStore, name, domain, email string) (CreatedTenant, bool, error) {
	t, err := store.ByDomain(ctx, domain)
	if errors.Is(err, tenancy.ErrNotFound) {
		return CreatedTenant{}, false, nil
	}
	if err != nil {
		return CreatedTenant{}, false, err
	}
	var (
		owner auth.Staff
		found bool
	)
	err = pool.WithTenantTx(db.WithTenantID(ctx, t.ID), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		owner, found, err = auth.FindStaff(ctx, tx, email)
		return err
	})
	if err != nil {
		return CreatedTenant{}, false, fmt.Errorf("check the existing tenant: %w", err)
	}
	if t.Name != name || !found || owner.Role != auth.RoleOwner {
		return CreatedTenant{}, false, ErrDomainTaken
	}
	return CreatedTenant{TenantUUID: t.UUID, Domain: domain, OwnerEmail: email, OwnerActive: owner.Active, Existed: true}, true, nil
}
