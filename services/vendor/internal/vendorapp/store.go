package vendorapp

import (
	"context"
	"errors"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store runs every statement in a transaction. The pool must log in as, or switch to, a role that row-level
// security applies to (see Connect). Nothing here opens a connection that can read across tenants.
type Store struct {
	pool *pgxpool.Pool
}

// NewStore wraps a pool.
func NewStore(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

// Connect opens a pool that assumes role on every connection, so row-level security applies even when the login
// is a superuser or the table owner. An empty role keeps the login's own rights (tests that seed data).
func Connect(ctx context.Context, url, role string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("vendor: parse database url: %w", err)
	}
	if role != "" {
		quoted := pgx.Identifier{role}.Sanitize()
		cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
			_, err := c.Exec(ctx, "SET ROLE "+quoted)
			return err
		}
	}
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("vendor: open pool: %w", err)
	}
	if err := p.Ping(ctx); err != nil {
		p.Close()
		return nil, fmt.Errorf("vendor: ping: %w", err)
	}
	return p, nil
}

// Ping checks that the database answers.
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// ErrNoTenant is returned when a tenant scoped call gets no tenant. It fails closed.
var ErrNoTenant = errors.New("vendor: no tenant")

// scope says which row-level security settings a transaction carries. Settings are SET LOCAL, so they die with
// the transaction and cannot leak to the next user of a pooled connection.
type scope struct {
	tenantID  int64  // app.tenant_id
	lookupKey string // app.lookup_key: reveals the one credential row with this key_id
	operator  bool   // app.vendor_operator: lets the operator list tenants
}

func (s *Store) run(ctx context.Context, sc scope, fn func(tx pgx.Tx) error) (err error) {
	tx, err := s.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("vendor: begin: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx)) // a cancelled request must still release the connection
		}
	}()
	set := func(name, value string) error {
		_, e := tx.Exec(ctx, "SELECT set_config($1, $2, true)", name, value)
		return e
	}
	if sc.tenantID > 0 {
		if err = set("app.tenant_id", strconv.FormatInt(sc.tenantID, 10)); err != nil {
			return fmt.Errorf("vendor: set tenant: %w", err)
		}
	}
	if sc.lookupKey != "" {
		if err = set("app.lookup_key", sc.lookupKey); err != nil {
			return fmt.Errorf("vendor: set lookup key: %w", err)
		}
	}
	if sc.operator {
		if err = set("app.vendor_operator", "on"); err != nil {
			return fmt.Errorf("vendor: set operator: %w", err)
		}
	}
	if err = fn(tx); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("vendor: commit: %w", err)
	}
	return nil
}

// inTenant runs fn in a transaction scoped to one tenant.
func (s *Store) inTenant(ctx context.Context, tenantID int64, fn func(tx pgx.Tx) error) error {
	if tenantID <= 0 {
		return ErrNoTenant
	}
	return s.run(ctx, scope{tenantID: tenantID}, fn)
}

// inOperator runs fn in a transaction that may list tenants. It sees no tenant owned rows.
func (s *Store) inOperator(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return s.run(ctx, scope{operator: true}, fn)
}

// inGlobal runs fn with no tenant set, for tables that belong to nobody (rates).
func (s *Store) inGlobal(ctx context.Context, fn func(tx pgx.Tx) error) error {
	return s.run(ctx, scope{}, fn)
}

// isBadUUID reports whether err is Postgres rejecting text as a uuid, which for a lookup means "no such row".
func isBadUUID(err error) bool {
	var pe *pgconn.PgError
	return errors.As(err, &pe) && pe.Code == "22P02"
}
