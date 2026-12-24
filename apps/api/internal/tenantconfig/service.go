package tenantconfig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig/tenantconfigdb"
)

// DefaultTenant says which tenant is the platform default for messaging. It returns 0 when none is flagged.
type DefaultTenant interface {
	PlatformDefaultTenantID(ctx context.Context) (int64, error)
}

// Service sets, revokes and resolves provider credentials. Every method that works on the current tenant reads it
// from the context (db.WithTenantID).
type Service struct {
	Pool *db.Pool
	Keys *secretbox.Keyring
	// Default finds the platform default tenant for the messaging fallback. Nil turns the fallback off.
	Default DefaultTenant
	Log     *slog.Logger
	Now     func() time.Time
}

// Actor is who changes a configuration, for the audit row.
type Actor struct {
	StaffID int64
	IP      string
}

// Status is the public view of a configuration slot: never a credential.
type Status struct {
	UUID      string
	Kind      Kind
	Provider  string
	Status    string // "active" or "revoked"
	Hint      string // masked end of one field, empty when revoked
	Version   int32
	RotatedAt time.Time
	RevokedAt *time.Time
}

// Resolved is what a provider adapter gets to work with. Printing it shows no credential.
type Resolved struct {
	Kind     Kind
	Provider string
	Creds    Creds
	Version  int32
	// SourceTenantID is the tenant whose row was used: the caller's, or the platform default's on a fallback.
	SourceTenantID int64
	Fallback       bool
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

// aad binds sealed credentials to the slot, so bytes copied to another tenant, kind or provider do not open.
func aad(tenantID int64, kind Kind, provider string) []byte {
	return []byte("provider_config|" + strconv.FormatInt(tenantID, 10) + "|" + string(kind) + "|" + provider)
}

func toStatus(uuid, kind, provider, status, hint string, version int32, rotated time.Time, revoked *time.Time) Status {
	return Status{UUID: uuid, Kind: Kind(kind), Provider: provider, Status: status, Hint: hint, Version: version,
		RotatedAt: rotated, RevokedAt: revoked}
}

// Set stores the credentials of a kind for the current tenant: the first call creates the slot, a later one rotates
// it. The credentials are validated against the provider's schema, sealed, and the change is audited without them.
func (s *Service) Set(ctx context.Context, a Actor, kind Kind, provider string, c Creds) (Status, error) {
	if err := auth.CheckNotImpersonating(ctx); err != nil {
		return Status{}, err
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Status{}, db.ErrNoTenant
	}
	hint, err := Validate(kind, provider, c)
	if err != nil {
		return Status{}, err
	}
	plain, err := json.Marshal(map[string]string(c))
	if err != nil {
		return Status{}, fmt.Errorf("tenantconfig: encode: %w", err)
	}
	sealed, err := s.Keys.Seal(plain, aad(tenantID, kind, provider))
	if err != nil {
		return Status{}, fmt.Errorf("tenantconfig: seal: %w", err)
	}
	now := s.now()
	var out Status
	err = s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r, err := tenantconfigdb.New(tx).UpsertProviderConfig(ctx, tenantconfigdb.UpsertProviderConfigParams{
			TenantID: tenantID, Kind: string(kind), Provider: provider, KeyID: &sealed.KeyID,
			WrappedDek: sealed.WrappedDEK, Ciphertext: sealed.Ciphertext, Hint: hint, Now: now})
		if err != nil {
			return err
		}
		out = toStatus(r.Uuid, r.Kind, r.Provider, r.Status, r.Hint, r.Version, r.RotatedAt, r.RevokedAt)
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{ActorType: "staff", ActorID: a.StaffID, IP: a.IP,
			Action: "provider_config.set", Entity: "provider_config", EntityID: r.ID,
			Detail: map[string]any{"kind": string(kind), "provider": provider, "version": r.Version, "key_id": sealed.KeyID}})
	})
	if err != nil {
		return Status{}, fmt.Errorf("tenantconfig: set: %w", err)
	}
	return out, nil
}

// Revoke destroys the credentials of a kind for the current tenant. The slot stays, marked revoked. It returns
// ErrNotFound when there is no active configuration.
func (s *Service) Revoke(ctx context.Context, a Actor, kind Kind) (Status, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Status{}, db.ErrNoTenant
	}
	if !kind.Valid() {
		return Status{}, ErrBadKind
	}
	now := s.now()
	var out Status
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r, err := tenantconfigdb.New(tx).RevokeProviderConfig(ctx, tenantconfigdb.RevokeProviderConfigParams{
			TenantID: tenantID, Kind: string(kind), Now: &now})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out = toStatus(r.Uuid, r.Kind, r.Provider, r.Status, r.Hint, r.Version, r.RotatedAt, r.RevokedAt)
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{ActorType: "staff", ActorID: a.StaffID, IP: a.IP,
			Action: "provider_config.revoke", Entity: "provider_config", EntityID: r.ID,
			Detail: map[string]any{"kind": string(kind), "provider": r.Provider}})
	})
	if errors.Is(err, ErrNotFound) {
		return Status{}, err
	}
	if err != nil {
		return Status{}, fmt.Errorf("tenantconfig: revoke: %w", err)
	}
	return out, nil
}

// List returns the slots of the current tenant, without credentials.
func (s *Service) List(ctx context.Context) ([]Status, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	out := []Status{}
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tenantconfigdb.New(tx).ListProviderConfigs(ctx, tenantID)
		if err != nil {
			return err
		}
		for _, r := range rows {
			out = append(out, toStatus(r.Uuid, r.Kind, r.Provider, r.Status, r.Hint, r.Version, r.RotatedAt, r.RevokedAt))
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("tenantconfig: list: %w", err)
	}
	return out, nil
}

// Resolve returns the credentials to use for kind on behalf of the tenant in ctx. The tenant's own active
// configuration wins. For a messaging kind with no own configuration the platform default tenant's is used; it is
// read here, at use time, and never copied into the tenant. For payment and ERP there is no fallback: the answer is a
// *NotConfiguredError (errors.Is(err, ErrNotConfigured)).
func (s *Service) Resolve(ctx context.Context, kind Kind) (Resolved, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Resolved{}, db.ErrNoTenant
	}
	if !kind.Valid() {
		return Resolved{}, ErrBadKind
	}
	if r, found, err := s.load(ctx, tenantID, kind); err != nil {
		return Resolved{}, err
	} else if found {
		return r, nil
	}
	if kind.Messaging() && s.Default != nil {
		def, err := s.Default.PlatformDefaultTenantID(ctx)
		if err != nil {
			return Resolved{}, fmt.Errorf("tenantconfig: default tenant: %w", err)
		}
		if def > 0 && def != tenantID {
			r, found, err := s.load(ctx, def, kind)
			if err != nil {
				return Resolved{}, err
			}
			if found {
				r.Fallback = true
				return r, nil
			}
		}
	}
	return Resolved{}, &NotConfiguredError{Kind: kind}
}

// load reads and opens one slot under its own tenant scope. A revoked or missing slot is not found.
func (s *Service) load(ctx context.Context, tenantID int64, kind Kind) (Resolved, bool, error) {
	var (
		row   tenantconfigdb.GetProviderConfigRow
		found bool
	)
	err := s.Pool.WithTenantTx(db.WithTenantID(ctx, tenantID), func(ctx context.Context, tx pgx.Tx) error {
		r, err := tenantconfigdb.New(tx).GetProviderConfig(ctx, tenantconfigdb.GetProviderConfigParams{TenantID: tenantID, Kind: string(kind)})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		row, found = r, r.Status == "active"
		return nil
	})
	if err != nil {
		return Resolved{}, false, fmt.Errorf("tenantconfig: read: %w", err)
	}
	if !found {
		return Resolved{}, false, nil
	}
	if row.KeyID == nil {
		return Resolved{}, false, errors.New("tenantconfig: active configuration without a key id")
	}
	sealed := secretbox.Sealed{KeyID: *row.KeyID, WrappedDEK: row.WrappedDek, Ciphertext: row.Ciphertext}
	plain, err := s.Keys.Open(sealed, aad(tenantID, kind, row.Provider))
	if err != nil {
		// Say which slot, never what was in it.
		return Resolved{}, false, fmt.Errorf("tenantconfig: open %s configuration of tenant %d: %w", kind, tenantID, err)
	}
	var c map[string]string
	if err := json.Unmarshal(plain, &c); err != nil {
		return Resolved{}, false, fmt.Errorf("tenantconfig: stored credentials of %s are damaged", kind)
	}
	if sealed.KeyID != s.Keys.ActiveID() {
		s.rewrap(ctx, tenantID, kind, row, sealed)
	}
	return Resolved{Kind: kind, Provider: row.Provider, Creds: Creds(c), Version: row.Version, SourceTenantID: tenantID}, true, nil
}

// rewrap moves the data key of a slot to the active master key, so an old master key can be retired once no row
// names it any more. It is best effort: a failure is logged and the next use tries again. The write is guarded by
// the old key id, so two processes doing it at once cannot undo each other.
func (s *Service) rewrap(ctx context.Context, tenantID int64, kind Kind, row tenantconfigdb.GetProviderConfigRow, old secretbox.Sealed) {
	next, err := s.Keys.Rewrap(old, aad(tenantID, kind, row.Provider))
	if err != nil {
		s.log().WarnContext(ctx, "provider config rewrap failed", "tenant_id", tenantID, "kind", string(kind), "error", err)
		return
	}
	err = s.Pool.WithTenantTx(db.WithTenantID(context.WithoutCancel(ctx), tenantID), func(ctx context.Context, tx pgx.Tx) error {
		_, err := tenantconfigdb.New(tx).SetWrappedKey(ctx, tenantconfigdb.SetWrappedKeyParams{
			ID: row.ID, TenantID: tenantID, KeyID: &next.KeyID, WrappedDek: next.WrappedDEK, Now: s.now(), OldKeyID: row.KeyID, Version: row.Version})
		return err
	})
	if err != nil {
		s.log().WarnContext(ctx, "provider config rewrap failed", "tenant_id", tenantID, "kind", string(kind), "error", err)
	}
}
