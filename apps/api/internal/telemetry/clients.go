package telemetry

import (
	"context"
	"errors"
	"net"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/redis/go-redis/v9"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// Database and Redis spans are made only inside a traced request or event. The background loops query and poll all
// the time, and a trace of each poll would say nothing.
func child(ctx context.Context, t trace.Tracer, name string, attrs ...attribute.KeyValue) (context.Context, trace.Span) {
	if !trace.SpanFromContext(ctx).IsRecording() {
		return ctx, nil
	}
	return t.Start(ctx, name, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(attrs...))
}

type spanKey struct{ name string }

var dbSpanKey = spanKey{"db"}

// DBTracer makes a span per statement. It returns nil when telemetry is off.
func (t *Telemetry) DBTracer() pgx.QueryTracer {
	if t == nil {
		return nil
	}
	return dbTracer{t.Tracer()}
}

type dbTracer struct{ tracer trace.Tracer }

// TraceQueryStart implements pgx.QueryTracer. The statement's text and arguments are not recorded.
func (d dbTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	ctx, span := child(ctx, d.tracer, "db "+statementName(q.SQL), attribute.String("db.system.name", "postgresql"))
	// Stored even when nil, so the end of this statement never ends a span that is not its own.
	return context.WithValue(ctx, dbSpanKey, span)
}

// TraceQueryEnd implements pgx.QueryTracer. Only the SQLSTATE of an error is kept: a message can quote row values.
func (d dbTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryEndData) {
	span, _ := ctx.Value(dbSpanKey).(trace.Span)
	if span == nil {
		return
	}
	if q.Err != nil && !errors.Is(q.Err, pgx.ErrNoRows) {
		var pe *pgconn.PgError
		if errors.As(q.Err, &pe) {
			span.SetAttributes(attribute.String("db.response.status_code", pe.Code))
		}
		span.SetStatus(codes.Error, "query failed")
	}
	span.End()
}

var sqlVerbs = map[string]bool{"select": true, "insert": true, "update": true, "delete": true, "with": true, "set": true,
	"begin": true, "commit": true, "rollback": true, "savepoint": true, "release": true, "create": true, "alter": true,
	"drop": true, "lock": true, "copy": true}

// statementName is the sqlc query name, or the leading keyword of a hand written statement. It never returns other
// text of the statement, which may hold values.
func statementName(sql string) string {
	s := strings.TrimSpace(sql)
	if rest, ok := strings.CutPrefix(s, "-- name: "); ok {
		if f := strings.Fields(rest); len(f) > 0 {
			return f[0]
		}
	}
	if f := strings.Fields(s); len(f) > 0 {
		if v := strings.ToLower(strings.TrimRight(f[0], ";")); sqlVerbs[v] {
			return v
		}
	}
	return "statement"
}

// RedisHook makes a span per command. It returns nil when telemetry is off.
func (t *Telemetry) RedisHook() redis.Hook {
	if t == nil {
		return nil
	}
	return redisHook{t.Tracer()}
}

type redisHook struct{ tracer trace.Tracer }

func (redisHook) DialHook(next redis.DialHook) redis.DialHook {
	return func(ctx context.Context, network, addr string) (net.Conn, error) { return next(ctx, network, addr) }
}

// ProcessHook records the command's name only: its arguments are keys and values.
func (h redisHook) ProcessHook(next redis.ProcessHook) redis.ProcessHook {
	return func(ctx context.Context, cmd redis.Cmder) error {
		sctx, span := child(ctx, h.tracer, "redis "+cmd.Name(), attribute.String("db.system.name", "redis"))
		if span == nil {
			return next(ctx, cmd)
		}
		err := next(sctx, cmd)
		endRedis(span, err)
		return err
	}
}

func (h redisHook) ProcessPipelineHook(next redis.ProcessPipelineHook) redis.ProcessPipelineHook {
	return func(ctx context.Context, cmds []redis.Cmder) error {
		sctx, span := child(ctx, h.tracer, "redis pipeline", attribute.String("db.system.name", "redis"),
			attribute.Int("db.operation.batch.size", len(cmds)))
		if span == nil {
			return next(ctx, cmds)
		}
		err := next(sctx, cmds)
		endRedis(span, err)
		return err
	}
}

func endRedis(span trace.Span, err error) {
	if err != nil && !errors.Is(err, redis.Nil) {
		span.SetStatus(codes.Error, "command failed")
	}
	span.End()
}
