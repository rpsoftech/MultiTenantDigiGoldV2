// Package pageconfig stores the versioned page config the render engine builds a tenant's pages from. Saving makes
// a new version and makes it the live one; versions never change. Only the live version is public.
package pageconfig

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pageconfig/pageconfigdb"
)

const scopeWeb = "web"

var (
	// ErrNotFound means the tenant has no such version.
	ErrNotFound = errors.New("pageconfig: version not found")
	// ErrConflict means the live version is not the one the change was made from.
	ErrConflict = errors.New("pageconfig: the live version has changed")
)

// Version is one saved config. Config is empty in lists.
type Version struct {
	Version       int32
	SchemaVersion int32
	Config        json.RawMessage
	PublishedAt   time.Time // zero for the default of a tenant that saved nothing
	Live          bool
}

// Actor is the staff member making a change.
type Actor struct {
	StaffID int64
	IP      string
}

// Service reads and writes page config for the tenant in the context.
type Service struct {
	Pool *db.Pool
	Now  func() time.Time // nil means time.Now
	// SIPDisabled says in the live config that there are no savings plans, so that the apps hide them.
	SIPDisabled bool
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) tx(ctx context.Context, fn func(ctx context.Context, q *pageconfigdb.Queries, tx pgx.Tx, tenantID int64) error) error {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	return s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return fn(ctx, pageconfigdb.New(tx), tx, tenantID)
	})
}

// Live returns the public config. A tenant that has saved nothing gets the default as version 0.
func (s *Service) Live(ctx context.Context, brandName string) (Version, error) {
	out := Version{SchemaVersion: SchemaVersion, Config: DefaultConfig(brandName), Live: true}
	err := s.tx(ctx, func(ctx context.Context, q *pageconfigdb.Queries, _ pgx.Tx, tenantID int64) error {
		row, err := q.GetLiveVersion(ctx, pageconfigdb.GetLiveVersionParams{TenantID: tenantID, Scope: scopeWeb})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("pageconfig: live: %w", err)
		}
		out = Version{Version: row.Version, SchemaVersion: row.SchemaVersion, Config: row.Config,
			PublishedAt: row.PublishedAt, Live: true}
		return nil
	})
	return out, err
}

// Get returns one saved version.
func (s *Service) Get(ctx context.Context, version int32) (Version, error) {
	var out Version
	err := s.tx(ctx, func(ctx context.Context, q *pageconfigdb.Queries, _ pgx.Tx, tenantID int64) error {
		row, err := q.GetVersion(ctx, pageconfigdb.GetVersionParams{TenantID: tenantID, Scope: scopeWeb, Version: version})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return fmt.Errorf("pageconfig: get: %w", err)
		}
		out = Version{Version: row.Version, SchemaVersion: row.SchemaVersion, Config: row.Config,
			PublishedAt: row.PublishedAt, Live: row.IsLive}
		return nil
	})
	return out, err
}

// List returns the saved versions, newest first, at most 100.
func (s *Service) List(ctx context.Context) ([]Version, error) {
	out := []Version{}
	err := s.tx(ctx, func(ctx context.Context, q *pageconfigdb.Queries, _ pgx.Tx, tenantID int64) error {
		rows, err := q.ListVersions(ctx, pageconfigdb.ListVersionsParams{TenantID: tenantID, Scope: scopeWeb})
		if err != nil {
			return fmt.Errorf("pageconfig: list: %w", err)
		}
		for _, r := range rows {
			out = append(out, Version{Version: r.Version, SchemaVersion: r.SchemaVersion, PublishedAt: r.PublishedAt, Live: r.IsLive})
		}
		return nil
	})
	return out, err
}

// Save validates config and makes it the next, live version. base is the live version the change was made from (0
// when there is none): a different one is ErrConflict, so two editors never overwrite each other and a retried
// save never adds a second version.
func (s *Service) Save(ctx context.Context, a Actor, base int32, config []byte) (Version, error) {
	if err := Validate(config); err != nil {
		return Version{}, err
	}
	return s.publish(ctx, a, base, "page_config.save", func(context.Context, *pageconfigdb.Queries, int64) ([]byte, error) {
		return config, nil
	})
}

// Restore saves a copy of an older version as the next, live one. It is validated again, because the schema may
// have moved on since.
func (s *Service) Restore(ctx context.Context, a Actor, base, version int32) (Version, error) {
	return s.publish(ctx, a, base, "page_config.restore", func(ctx context.Context, q *pageconfigdb.Queries, tenantID int64) ([]byte, error) {
		row, err := q.GetVersion(ctx, pageconfigdb.GetVersionParams{TenantID: tenantID, Scope: scopeWeb, Version: version})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, ErrNotFound
		}
		if err != nil {
			return nil, fmt.Errorf("pageconfig: restore: %w", err)
		}
		return row.Config, Validate(row.Config)
	})
}

func (s *Service) publish(ctx context.Context, a Actor, base int32, action string,
	source func(context.Context, *pageconfigdb.Queries, int64) ([]byte, error)) (Version, error) {
	var out Version
	err := s.tx(ctx, func(ctx context.Context, q *pageconfigdb.Queries, tx pgx.Tx, tenantID int64) error {
		if err := q.LockScope(ctx, pageconfigdb.LockScopeParams{TenantID: tenantID, Scope: scopeWeb}); err != nil {
			return fmt.Errorf("pageconfig: lock: %w", err)
		}
		var live int32
		row, err := q.GetLiveVersion(ctx, pageconfigdb.GetLiveVersionParams{TenantID: tenantID, Scope: scopeWeb})
		switch {
		case err == nil:
			live = row.Version
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("pageconfig: live: %w", err)
		}
		if live != base {
			return ErrConflict
		}
		config, err := source(ctx, q, tenantID)
		if err != nil {
			return err
		}
		if err := q.RetireLiveVersion(ctx, pageconfigdb.RetireLiveVersionParams{TenantID: tenantID, Scope: scopeWeb}); err != nil {
			return fmt.Errorf("pageconfig: retire: %w", err)
		}
		// Every save makes its version live, so the next number follows the live one.
		next := live + 1
		ins, err := q.InsertVersion(ctx, pageconfigdb.InsertVersionParams{TenantID: tenantID, Version: next,
			SchemaVersion: SchemaVersion, Scope: scopeWeb, Config: config, StaffID: a.StaffID})
		if err != nil {
			return fmt.Errorf("pageconfig: insert: %w", err)
		}
		out = Version{Version: next, SchemaVersion: SchemaVersion, Config: config, PublishedAt: ins.PublishedAt, Live: true}
		return audit.Append(ctx, tx, tenantID, s.now(), audit.Entry{ActorType: "staff", ActorID: a.StaffID,
			Action: action, Entity: "config_version", EntityID: ins.ID, IP: a.IP, Detail: map[string]any{"version": next}})
	})
	return out, err
}
