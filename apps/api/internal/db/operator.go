package db

import "context"

// Operator kinds. They are the actor_type the audit trigger stamps (db/migrations/0034_platform_admin.sql).
const (
	OperatorPlatform      = "platform"
	OperatorImpersonation = "god_impersonation"
)

// Operator is a platform user a request acts for. Every audit row written in such a transaction carries it, whichever
// module writes the row. ID is the staff_users id of the platform user.
type Operator struct {
	Kind string
	ID   int64
}

type operatorKey struct{}

// WithOperator returns a context whose transactions audit as the platform user o.
func WithOperator(ctx context.Context, o Operator) context.Context {
	return context.WithValue(ctx, operatorKey{}, o)
}

// OperatorFrom returns the platform user stored in ctx.
func OperatorFrom(ctx context.Context) (Operator, bool) {
	o, ok := ctx.Value(operatorKey{}).(Operator)
	return o, ok && o.Kind != "" && o.ID > 0
}
