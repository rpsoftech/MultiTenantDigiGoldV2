// Package db is the context-aware data layer: pooled access, transactions that set the tenant for row-level
// security, and the migration runner.
package db

import (
	"context"
	"errors"
)

// ErrNoTenant is returned when a tenant scoped call has no tenant in its context. It fails closed.
var ErrNoTenant = errors.New("db: no tenant in context")

type tenantKey struct{}

// WithTenantID returns a context that carries the internal tenant id for row-level security.
// The id never leaves the server.
func WithTenantID(ctx context.Context, id int64) context.Context {
	return context.WithValue(ctx, tenantKey{}, id)
}

// TenantID returns the tenant id stored in ctx.
func TenantID(ctx context.Context) (int64, bool) {
	id, ok := ctx.Value(tenantKey{}).(int64)
	return id, ok && id > 0
}
