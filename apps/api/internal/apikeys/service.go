package apikeys

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/apikeys/apikeysdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
)

var (
	// ErrUnauthorized is every reason a presented key is refused: malformed, unknown, wrong secret, revoked. They are
	// not told apart, so a caller learns nothing about which keys exist.
	ErrUnauthorized = errors.New("apikeys: unauthorized")
	// ErrNotFound is a key that does not exist for this tenant, or is already revoked.
	ErrNotFound = errors.New("apikeys: key not found")
	// ErrBadName is an empty or too long name.
	ErrBadName = errors.New("apikeys: name must be 1 to 80 characters")
)

// TenantLookup finds a tenant by its internal id, for the status check. tenancy.PGStore is one.
type TenantLookup interface {
	ByID(ctx context.Context, id int64) (tenancy.Tenant, error)
}

// Service makes, lists, revokes and checks API keys.
type Service struct {
	Pool    *db.Pool
	Tenants TenantLookup
	Log     *slog.Logger
	Now     func() time.Time
}

// Actor is the staff member who changes a key, for the audit row.
type Actor struct {
	StaffID int64
	IP      string
}

// Info is the public view of a key: never the key and never its hash.
type Info struct {
	UUID       string
	Name       string
	Prefix     string
	Scopes     []string
	Status     string // "active" or "revoked"
	CreatedAt  time.Time
	RevokedAt  *time.Time
	LastUsedAt *time.Time
}

// Principal is the caller of a request made with a key. The tenant comes from the key.
type Principal struct {
	KeyUUID    string
	Prefix     string
	Scopes     []string
	TenantID   int64 // internal: stays on the server
	TenantUUID string
	// TenantStatus is the shop's state when the key was used. A lapsed shop may still be read.
	TenantStatus tenancy.Status
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// Create makes a key for the current tenant. The secret is in the return value and nowhere else: it is not stored,
// logged or audited. Hand it to the caller once.
func (s *Service) Create(ctx context.Context, a Actor, name string, scopes []string) (Info, Secret, error) {
	if err := auth.CheckNotImpersonating(ctx); err != nil {
		return Info{}, "", err
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Info{}, "", db.ErrNoTenant
	}
	name = strings.TrimSpace(name)
	if n := utf8.RuneCountInString(name); n < 1 || n > 80 {
		return Info{}, "", ErrBadName
	}
	scopes, err := NormalizeScopes(scopes)
	if err != nil {
		return Info{}, "", err
	}
	var out Info
	now := s.now()
	// A prefix clash (one in 36^8) is retried with a fresh key.
	for attempt := 0; attempt < 3; attempt++ {
		k, err := Generate()
		if err != nil {
			return Info{}, "", err
		}
		var createdBy *int64
		if a.StaffID > 0 {
			createdBy = &a.StaffID
		}
		err = s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			r, err := apikeysdb.New(tx).InsertAPIKey(ctx, apikeysdb.InsertAPIKeyParams{
				TenantID: tenantID, Name: name, Prefix: k.Prefix, KeyHash: k.Hash, Scopes: scopes, CreatedBy: createdBy, Now: now})
			if err != nil {
				return err
			}
			out = Info{UUID: r.Uuid, Name: r.Name, Prefix: r.Prefix, Scopes: r.Scopes, Status: r.Status, CreatedAt: r.CreatedAt}
			return audit.Append(ctx, tx, tenantID, now, audit.Entry{ActorType: "staff", ActorID: a.StaffID, IP: a.IP,
				Action: "api_key.create", Entity: "api_key", EntityID: r.ID,
				Detail: map[string]any{"name": name, "prefix": k.Prefix, "scopes": scopes}})
		})
		if err == nil {
			return out, k.Plain, nil
		}
		if !isUniqueViolation(err) {
			return Info{}, "", fmt.Errorf("apikeys: create: %w", err)
		}
	}
	return Info{}, "", errors.New("apikeys: create: no free prefix")
}

// List returns the keys of the current tenant, newest first, active and revoked.
func (s *Service) List(ctx context.Context) ([]Info, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	out := []Info{}
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := apikeysdb.New(tx).ListAPIKeys(ctx, tenantID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			out = append(out, Info{UUID: r.Uuid, Name: r.Name, Prefix: r.Prefix, Scopes: r.Scopes, Status: r.Status,
				CreatedAt: r.CreatedAt, RevokedAt: r.RevokedAt, LastUsedAt: r.LastUsedAt})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("apikeys: list: %w", err)
	}
	return out, nil
}

// Revoke stops a key of the current tenant. It takes effect on the next request. ErrNotFound for another tenant's
// key, an unknown key or one already revoked.
func (s *Service) Revoke(ctx context.Context, a Actor, keyUUID string) (Info, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Info{}, db.ErrNoTenant
	}
	now := s.now()
	var out Info
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r, err := apikeysdb.New(tx).RevokeAPIKey(ctx, apikeysdb.RevokeAPIKeyParams{TenantID: tenantID, Uuid: keyUUID, Now: &now})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out = Info{UUID: r.Uuid, Name: r.Name, Prefix: r.Prefix, Scopes: r.Scopes, Status: r.Status, CreatedAt: r.CreatedAt, RevokedAt: r.RevokedAt}
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{ActorType: "staff", ActorID: a.StaffID, IP: a.IP,
			Action: "api_key.revoke", Entity: "api_key", EntityID: r.ID,
			Detail: map[string]any{"name": r.Name, "prefix": r.Prefix}})
	})
	if errors.Is(err, ErrNotFound) {
		return Info{}, err
	}
	if err != nil {
		return Info{}, fmt.Errorf("apikeys: revoke: %w", err)
	}
	return out, nil
}

// Authenticate resolves a presented key to its principal. The tenant is found from the key itself. Every refusal is
// ErrUnauthorized; a suspended tenant or a lapsed tenant on a write is the tenancy error of that state.
func (s *Service) Authenticate(ctx context.Context, plain, method string) (Principal, error) {
	prefix, err := Parse(plain)
	if err != nil {
		return Principal{}, ErrUnauthorized
	}
	var (
		row  apikeysdb.GetKeyByPrefixRow
		seen bool
	)
	// The tenant is not known yet: the key_lookup policy shows the one row of this prefix, for this transaction.
	err = s.Pool.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := apikeysdb.New(tx)
		if err := q.SetKeyLookup(ctx, prefix); err != nil {
			return err
		}
		r, err := q.GetKeyByPrefix(ctx, prefix)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		row, seen = r, err == nil
		return err
	})
	if err != nil {
		return Principal{}, fmt.Errorf("apikeys: lookup: %w", err)
	}
	// The hash is compared even when no row was found, so the answer takes the same time.
	stored := row.KeyHash
	if !seen {
		stored = make([]byte, 32)
	}
	if !Matches(plain, stored) || !seen || row.Status != "active" {
		return Principal{}, ErrUnauthorized
	}
	tenant, err := s.Tenants.ByID(ctx, row.TenantID)
	if err != nil {
		return Principal{}, fmt.Errorf("apikeys: tenant: %w", err)
	}
	if err := tenant.Check(method); err != nil {
		return Principal{}, err
	}
	s.touch(ctx, row.TenantID, row.ID)
	return Principal{KeyUUID: row.Uuid, Prefix: prefix, Scopes: row.Scopes, TenantID: row.TenantID, TenantUUID: tenant.UUID, TenantStatus: tenant.Status}, nil
}

// touch records the use. It is best effort and throttled in the query: a failure never refuses the request.
func (s *Service) touch(ctx context.Context, tenantID, keyID int64) {
	err := s.Pool.WithTenantTx(db.WithTenantID(context.WithoutCancel(ctx), tenantID), func(ctx context.Context, tx pgx.Tx) error {
		return apikeysdb.New(tx).TouchAPIKeyUsage(ctx, apikeysdb.TouchAPIKeyUsageParams{ApiKeyID: keyID, TenantID: tenantID, Now: s.now()})
	})
	if err != nil {
		s.log().WarnContext(ctx, "api key last use not recorded", "key_id", keyID, "error", err)
	}
}
