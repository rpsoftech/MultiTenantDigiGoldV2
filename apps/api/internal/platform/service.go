// Package platform is the API of platform (super admin) users: sign in, tenant onboarding, status and plans, tenant
// appearance, provider settings and impersonation. It owns no tables: it calls the modules that do.
//
// Who may do what (every route not listed for support is god only):
//
//	support  see the tenant list, change a tenant's appearance, work support tickets raised to the platform
//	god      all of that, plus everything else
package platform

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pageconfig"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
)

// Onboarding is a new tenant to create.
type Onboarding struct {
	Name          string
	Domain        string
	OwnerEmail    string
	OwnerPassword string
	// Plan is empty for the default.
	Plan string
}

// Onboarded is the tenant after onboarding. Existed is true when a repeat found it already there.
type Onboarded struct {
	TenantUUID string
	Existed    bool
}

var (
	// ErrDomainTaken means the domain belongs to a tenant with another name or owner.
	ErrDomainTaken = errors.New("platform: the domain already belongs to another tenant")
	// ErrInvalid wraps a value the caller has to correct; its text is safe to show.
	ErrInvalid = errors.New("platform: invalid value")
)

// Service holds what the platform routes call. Every field but Providers is required.
type Service struct {
	Pool     *db.Pool
	Auth     *auth.Service
	Tenants  tenancy.PGStore
	Resolver *tenancy.Resolver
	// Domains says where a shop's domain must point and which names no shop can take.
	Domains    tenancy.DomainPolicy
	PageConfig *pageconfig.Service
	// Terms lists and publishes the terms customers accept before KYC.
	Terms Terms
	// Providers serves the provider and vendor settings of a tenant. Nil without SECRETS_KEYS.
	Providers *tenantconfig.Service
	// Onboard creates a tenant, its domain and its owner. A repeat with the same values changes nothing. It returns
	// ErrDomainTaken, ErrInvalid or auth.ErrPlatformEmail for a request it refuses.
	Onboard func(ctx context.Context, in Onboarding) (Onboarded, error)
	Log     *slog.Logger
	Now     func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// change runs fn on the tenant t in one transaction with its audit row, then drops the cached copies of the tenant so
// the next request sees the change.
func (s *Service) change(ctx context.Context, t tenancy.Record, action string, detail map[string]any, ip string,
	fn func(ctx context.Context, tx pgx.Tx) error) error {
	ctx = db.WithTenantID(ctx, t.ID)
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		if err := fn(ctx, tx); err != nil {
			return err
		}
		return audit.Append(ctx, tx, t.ID, s.now(), audit.Entry{ActorType: db.OperatorPlatform, Action: action,
			Entity: "tenant", EntityID: t.ID, IP: ip, Detail: detail})
	})
	if err != nil {
		return fmt.Errorf("platform: %s: %w", action, err)
	}
	s.invalidate(ctx, t.Domains)
	return nil
}

func (s *Service) invalidate(ctx context.Context, domains []string) {
	for _, d := range domains {
		if err := s.Resolver.Invalidate(ctx, d); err != nil {
			// The entry expires on its own (the resolver's TTL), so the change still takes effect.
			s.Log.ErrorContext(ctx, "platform: tenant cache not invalidated", "error", err)
		}
	}
}
