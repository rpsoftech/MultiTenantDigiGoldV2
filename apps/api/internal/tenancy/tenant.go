// Package tenancy resolves the tenant of a request from its domain and carries it through the request context.
package tenancy

import (
	"context"
	"errors"
	"net"
	"strings"
	"time"
)

// Status is the lifecycle state of a tenant.
type Status string

const (
	StatusActive    Status = "active"
	StatusSuspended Status = "suspended"
	StatusLapsed    Status = "lapsed"
)

var (
	// ErrNotFound means no tenant owns the domain.
	ErrNotFound = errors.New("tenancy: tenant not found")
	// ErrSuspended means the tenant is suspended: nothing is served.
	ErrSuspended = errors.New("tenancy: tenant suspended")
	// ErrLapsed means the tenant has lapsed: reads are served, writes are refused.
	ErrLapsed = errors.New("tenancy: tenant lapsed")
)

// Tenant is the resolved tenant. The internal ID stays on the server and is never serialised.
type Tenant struct {
	ID          int64      `json:"-"`
	UUID        string     `json:"uuid"`
	Name        string     `json:"name"`
	Status      Status     `json:"status"`
	ExportUntil *time.Time `json:"export_until,omitempty"`
}

// Check reports whether a request with the given HTTP method may proceed for this tenant.
func (t Tenant) Check(method string) error {
	switch t.Status {
	case StatusActive:
		return nil
	case StatusLapsed:
		if method == "GET" || method == "HEAD" || method == "OPTIONS" {
			return nil
		}
		return ErrLapsed
	default: // suspended and any unknown status fail closed
		return ErrSuspended
	}
}

// CheckRequest is Check for a route of the shop's own domain. A lapsed tenant also serves the few writes that sign
// its people in and take its data out. The export writes end after ExportUntil.
func (t Tenant) CheckRequest(method, path string, now time.Time) error {
	err := t.Check(method)
	if !errors.Is(err, ErrLapsed) || method != "POST" {
		return err
	}
	if lapsedSignIn[path] || (isExportWrite(path) && t.ExportOpen(now)) {
		return nil
	}
	return err
}

// lapsedSignIn lists the POST routes that sign a person in or renew a session.
var lapsedSignIn = map[string]bool{
	"/v1/auth/staff/login":              true,
	"/v1/auth/staff/login/totp":         true,
	"/v1/auth/staff/login/totp/setup":   true,
	"/v1/auth/staff/login/totp/confirm": true,
	"/v1/auth/customer/otp/request":     true,
	"/v1/auth/customer/otp/verify":      true,
	"/v1/auth/refresh":                  true,
}

// isExportWrite reports whether path asks for a new export or for a download link to one.
func isExportWrite(path string) bool {
	if path == "/v1/admin/exports" {
		return true
	}
	rest, ok := strings.CutPrefix(path, "/v1/admin/exports/")
	if !ok {
		return false
	}
	id, ok := strings.CutSuffix(rest, "/link")
	return ok && id != "" && !strings.Contains(id, "/")
}

var ist = time.FixedZone("IST", 19800)

// ExportOpen reports whether the tenant may still export: up to and including the IST day of ExportUntil, or
// always when no date is set.
func (t Tenant) ExportOpen(now time.Time) bool {
	return t.ExportUntil == nil || now.In(ist).Format(time.DateOnly) <= t.ExportUntil.Format(time.DateOnly)
}

type ctxKey struct{}

// NewContext returns ctx carrying t.
func NewContext(ctx context.Context, t Tenant) context.Context {
	return context.WithValue(ctx, ctxKey{}, t)
}

// FromContext returns the tenant stored in ctx.
func FromContext(ctx context.Context) (Tenant, bool) {
	t, ok := ctx.Value(ctxKey{}).(Tenant)
	return t, ok
}

// NormalizeHost lowercases a Host header value and strips the port and any trailing dot.
func NormalizeHost(host string) string {
	host = strings.TrimSpace(strings.ToLower(host))
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimPrefix(strings.TrimSuffix(host, "]"), "[")
	return strings.TrimSuffix(host, ".")
}
