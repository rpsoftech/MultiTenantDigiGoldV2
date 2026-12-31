package db

import "context"

// Actor kinds recorded with every change log entry (db/migrations/0014_changelog.sql).
const (
	ActorStaff     = "staff"
	ActorCustomer  = "customer"
	ActorSystem    = "system"
	ActorAnonymous = "anonymous"
)

// Actor is who causes the writes of a transaction. Ref is the subject's public uuid for staff and customers, and the
// job name for system work. It never holds an internal id, a token or personal data.
type Actor struct {
	Kind string
	Ref  string
}

type actorKey struct{}

type requestIDKey struct{}

// WithActor returns a context whose transactions record actor a in the change log.
func WithActor(ctx context.Context, a Actor) context.Context {
	return context.WithValue(ctx, actorKey{}, a)
}

// ActorFrom returns the actor stored in ctx.
func ActorFrom(ctx context.Context) (Actor, bool) {
	a, ok := ctx.Value(actorKey{}).(Actor)
	return a, ok && a.Kind != ""
}

// WithRequestID returns a context whose transactions record the request id in the change log.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

// RequestIDFrom returns the request id stored in ctx.
func RequestIDFrom(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(requestIDKey{}).(string)
	return id, ok && id != ""
}
