package db

import (
	"context"
	"fmt"
	"strconv"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db/dbgen"
)

// Querier is the read and write surface shared by a pool and a transaction.
type Querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Pool wraps a pgx pool. Every method takes a context first and honours its cancellation and deadline.
type Pool struct {
	pool *pgxpool.Pool
}

// Option changes how Connect sets up the pool.
type Option func(*pgxpool.Config)

// WithTracer reports every statement to t. A nil t changes nothing.
func WithTracer(t pgx.QueryTracer) Option {
	return func(cfg *pgxpool.Config) {
		if t != nil {
			cfg.ConnConfig.Tracer = t
		}
	}
}

// Connect opens a pool. When role is set, every new connection assumes it so row-level security applies
// even if the login user is a superuser or owner.
func Connect(ctx context.Context, url, role string, opts ...Option) (*Pool, error) {
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		return nil, fmt.Errorf("db: parse url: %w", err)
	}
	if role != "" {
		quoted := pgx.Identifier{role}.Sanitize()
		cfg.AfterConnect = func(ctx context.Context, c *pgx.Conn) error {
			_, err := c.Exec(ctx, "SET ROLE "+quoted)
			return err
		}
	}
	for _, o := range opts {
		o(cfg)
	}
	p, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("db: open pool: %w", err)
	}
	if err := p.Ping(ctx); err != nil {
		p.Close()
		return nil, fmt.Errorf("db: ping: %w", err)
	}
	return &Pool{pool: p}, nil
}

// Close releases every connection.
func (p *Pool) Close() { p.pool.Close() }

// Ping checks that the database answers.
func (p *Pool) Ping(ctx context.Context) error { return p.pool.Ping(ctx) }

// Raw exposes the underlying pool for the migration runner and tests.
func (p *Pool) Raw() *pgxpool.Pool { return p.pool }

// WithTx runs fn in a transaction with no tenant set. Tenant owned tables return no rows in it.
func (p *Pool) WithTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return p.run(ctx, 0, fn)
}

// WithTenantTx runs fn in a transaction scoped to the tenant carried by ctx.
// It sets app.tenant_id with SET LOCAL semantics, so the value dies with the transaction and can never
// leak to the next request on the same pooled connection.
func (p *Pool) WithTenantTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	id, ok := TenantID(ctx)
	if !ok {
		return ErrNoTenant
	}
	return p.run(ctx, id, fn)
}

func (p *Pool) run(ctx context.Context, tenantID int64, fn func(ctx context.Context, tx pgx.Tx) error) (err error) {
	tx, err := p.pool.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return fmt.Errorf("db: begin: %w", err)
	}
	defer func() {
		if err != nil {
			// Roll back on a fresh context so a cancelled request still releases the connection.
			_ = tx.Rollback(context.WithoutCancel(ctx))
		}
	}()
	if tenantID > 0 {
		if err = dbgen.New(tx).SetTenant(ctx, strconv.FormatInt(tenantID, 10)); err != nil {
			return fmt.Errorf("db: set tenant: %w", err)
		}
	}
	actor, hasActor := ActorFrom(ctx)
	reqID, hasReq := RequestIDFrom(ctx)
	if hasActor || hasReq {
		// Read by the change log trigger. Unset values are logged as an unknown actor or no request id.
		if err = dbgen.New(tx).SetChangeContext(ctx, dbgen.SetChangeContextParams{
			ActorKind: actor.Kind, ActorRef: actor.Ref, RequestID: reqID,
		}); err != nil {
			return fmt.Errorf("db: set change context: %w", err)
		}
	}
	if op, ok := OperatorFrom(ctx); ok {
		if err = dbgen.New(tx).SetOperator(ctx, dbgen.SetOperatorParams{Kind: op.Kind, OperatorID: strconv.FormatInt(op.ID, 10)}); err != nil {
			return fmt.Errorf("db: set operator: %w", err)
		}
	}
	if err = fn(ctx, tx); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("db: commit: %w", err)
	}
	return nil
}
