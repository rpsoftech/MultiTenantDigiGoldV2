package server

import (
	"context"
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

// traceRequests makes a span per request. The span is named by the route's template, never by the path: a path or a
// query string can hold ids and download tokens. A caller's trace headers are ignored, so a client can neither join
// a trace of ours nor force one to be kept. Health probes are not traced.
func traceRequests(tracer trace.Tracer) fiber.Handler {
	return func(c fiber.Ctx) error {
		if p := c.Path(); p == "/healthz" || p == "/readyz" {
			return c.Next()
		}
		method := knownMethod(c.Method())
		parent := c.Context()
		ctx, span := tracer.Start(parent, method, trace.WithNewRoot(), trace.WithSpanKind(trace.SpanKindServer))
		defer span.End()
		c.SetContext(ctx)
		err := c.Next()

		status := c.Response().StatusCode()
		if err != nil { // the app's error handler writes the response after this returns
			status = fiber.StatusInternalServerError
			var fe *fiber.Error
			if errors.As(err, &fe) {
				status = fe.Code
			}
		}
		attrs := []attribute.KeyValue{
			attribute.String("http.request.method", method),
			attribute.Int("http.response.status_code", status),
		}
		// Without a match the current route is only the last middleware that ran.
		if c.Matched() {
			route := c.Route().Path
			span.SetName(method + " " + route)
			attrs = append(attrs, attribute.String("http.route", route))
		}
		if id, ok := requestTenant(c.Context()); ok {
			attrs = append(attrs, attribute.String("tenant.id", id))
		}
		if rid, ok := db.RequestIDFrom(c.Context()); ok {
			attrs = append(attrs, attribute.String("request.id", rid))
		}
		span.SetAttributes(attrs...)
		if status >= fiber.StatusInternalServerError {
			span.SetStatus(codes.Error, "")
		}
		return err
	}
}

// requestTenant is the public uuid of the request's tenant. The internal id never leaves the server.
func requestTenant(ctx context.Context) (string, bool) {
	t, ok := tenancy.FromContext(ctx)
	return t.UUID, ok && t.UUID != ""
}

func knownMethod(m string) string {
	switch m {
	case fiber.MethodGet, fiber.MethodHead, fiber.MethodPost, fiber.MethodPut, fiber.MethodPatch, fiber.MethodDelete,
		fiber.MethodOptions:
		return m
	}
	return "OTHER"
}
