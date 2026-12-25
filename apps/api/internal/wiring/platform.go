package wiring

import (
	"context"
	"errors"
	"fmt"
	"log/slog"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/kyc"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/platform"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
)

// WirePlatform switches on the platform API (/platform/v1) and, with it, the platform side of support tickets. It
// needs sign in; platform users can only sign in when SECRETS_KEYS is set, because their second factor is mandatory.
func WirePlatform(deps *server.Deps, pool *db.Pool, log *slog.Logger) {
	if deps.Auth == nil {
		return
	}
	svc := &platform.Service{Pool: pool, Auth: deps.Auth, Tenants: tenancy.PGStore{Pool: pool}, Resolver: deps.Resolver,
		Domains: deps.Domains, Terms: kyc.TermsBook{DB: pool},
		PageConfig: deps.PageConfig, Providers: deps.ProviderConfigs, Onboard: onboarder(pool), Log: log}
	deps.Platform = svc
	if deps.Support != nil && deps.SupportPlatformAuth == nil {
		deps.SupportPlatformAuth = svc.SupportAuth()
	}
}

// onboarder is CreateTenant as the platform API calls it.
func onboarder(pool *db.Pool) func(context.Context, platform.Onboarding) (platform.Onboarded, error) {
	return func(ctx context.Context, in platform.Onboarding) (platform.Onboarded, error) {
		out, err := CreateTenant(ctx, pool, NewTenant{Name: in.Name, Domain: in.Domain, OwnerEmail: in.OwnerEmail, Plan: in.Plan},
			func() (string, error) { return in.OwnerPassword, nil })
		switch {
		case errors.Is(err, ErrDomainTaken):
			return platform.Onboarded{}, platform.ErrDomainTaken
		case errors.Is(err, ErrInvalidTenantName):
			return platform.Onboarded{}, fmt.Errorf("%w: %w", platform.ErrInvalid, err)
		case errors.Is(err, tenancy.ErrInvalidDomain):
			return platform.Onboarded{}, fmt.Errorf("%w: invalid domain", platform.ErrInvalid)
		case err != nil:
			return platform.Onboarded{}, err
		}
		return platform.Onboarded{TenantUUID: out.TenantUUID, Existed: out.Existed}, nil
	}
}

// CreateSuperAdmin creates a platform account from the command line of the server, with an audit row.
func CreateSuperAdmin(ctx context.Context, pool *db.Pool, email, role, password string, log *slog.Logger) (auth.PlatformAccount, error) {
	svc, err := auth.NewAccountService(pool, log)
	if err != nil {
		return auth.PlatformAccount{}, err
	}
	ctx = db.WithActor(ctx, db.Actor{Kind: db.ActorSystem, Ref: "create-superadmin"})
	return svc.CreatePlatformAccount(ctx, nil, email, role, password, auth.Meta{})
}
