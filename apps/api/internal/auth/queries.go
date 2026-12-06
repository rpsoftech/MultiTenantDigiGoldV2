package auth

import (
	"embed"
	"fmt"
	"io/fs"
	"strings"
)

// Every SQL statement lives in its own file under queries/, headed by an sqlc style "-- name: Name :kind" line.
// They are loaded here and run through the tenant transaction layer.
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
			panic(fmt.Sprintf("auth: %s: %v", f, err))
		}
		if _, dup := out[name]; dup {
			panic("auth: duplicate query " + name)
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
		panic("auth: unknown query " + name)
	}
	return q
}
