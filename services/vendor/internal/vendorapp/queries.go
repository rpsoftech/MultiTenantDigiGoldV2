// Package vendor is the vendor platform: it publishes gold and silver rates, takes signed idempotent purchase
// orders from tenants, produces per tenant settlement statements and offers a small operator panel.
//
// The vendor is software only. Nothing here holds metal: rows record what the vendor sold, in integer paise and
// integer milligrams. There is no floating point on any money or metal path.
package vendorapp

import (
	"embed"
	"fmt"
	"io/fs"
	"strings"
)

// Every SQL statement lives in its own file under queries/, headed by an sqlc style "-- name: Name :kind" line.
//
//go:embed queries/*.sql
var queryFS embed.FS

var queries = mustLoadQueries(queryFS)

func mustLoadQueries(fsys fs.FS) map[string]string {
	files, err := fs.Glob(fsys, "queries/*.sql")
	if err != nil {
		panic(err)
	}
	out := make(map[string]string, len(files))
	for _, f := range files {
		raw, err := fs.ReadFile(fsys, f)
		if err != nil {
			panic(err)
		}
		name, sql, err := parseQuery(string(raw))
		if err != nil {
			panic(fmt.Sprintf("vendor: %s: %v", f, err))
		}
		if _, dup := out[name]; dup {
			panic("vendor: duplicate query " + name)
		}
		out[name] = sql
	}
	return out
}

// parseQuery splits the "-- name:" header from the statement and drops the trailing semicolon.
func parseQuery(raw string) (name, sql string, err error) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	head, body, ok := strings.Cut(raw, "\n")
	fields := strings.Fields(strings.TrimPrefix(head, "-- name:"))
	if !ok || !strings.HasPrefix(head, "-- name:") || len(fields) != 2 || !strings.HasPrefix(fields[1], ":") {
		return "", "", fmt.Errorf("first line must be \"-- name: Name :kind\"")
	}
	sql = strings.TrimSuffix(strings.TrimSpace(body), ";")
	if sql == "" {
		return "", "", fmt.Errorf("empty statement")
	}
	return fields[0], sql, nil
}

// sqlText returns the statement for name. A missing name is a programming error and panics.
func sqlText(name string) string {
	q, ok := queries[name]
	if !ok {
		panic("vendor: unknown query " + name)
	}
	return q
}
