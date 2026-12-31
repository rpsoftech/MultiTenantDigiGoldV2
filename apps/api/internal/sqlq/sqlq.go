// Package sqlq loads named SQL files. Every statement lives in its own file under a queries directory, headed by
// an sqlc style "-- name: Name :kind" line, so the files can move to generated code later without edits.
package sqlq

import (
	"fmt"
	"io/fs"
	"strings"
)

// Set maps a query name to its statement.
type Set map[string]string

// Load reads every *.sql file in dir. It panics on a malformed or duplicate query: that is a programming error.
func Load(fsys fs.FS, dir string) Set {
	files, err := fs.Glob(fsys, dir+"/*.sql")
	if err != nil {
		panic(err)
	}
	out := make(Set, len(files))
	for _, f := range files {
		raw, err := fs.ReadFile(fsys, f)
		if err != nil {
			panic(err)
		}
		name, sql, err := Parse(string(raw))
		if err != nil {
			panic(fmt.Sprintf("sqlq: %s: %v", f, err))
		}
		if _, dup := out[name]; dup {
			panic("sqlq: duplicate query " + name)
		}
		out[name] = sql
	}
	return out
}

// Parse splits the "-- name:" header from the statement and drops the trailing semicolon.
func Parse(raw string) (name, sql string, err error) {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	head, body, ok := strings.Cut(raw, "\n")
	fields := strings.Fields(strings.TrimPrefix(head, "-- name:"))
	if !ok || !strings.HasPrefix(head, "-- name:") || len(fields) != 2 || !strings.HasPrefix(fields[1], ":") {
		return "", "", fmt.Errorf(`first line must be "-- name: Name :kind"`)
	}
	sql = strings.TrimSuffix(strings.TrimSpace(body), ";")
	if sql == "" {
		return "", "", fmt.Errorf("empty statement")
	}
	return fields[0], sql, nil
}

// Q returns the statement for name. A missing name panics.
func (s Set) Q(name string) string {
	q, ok := s[name]
	if !ok {
		panic("sqlq: unknown query " + name)
	}
	return q
}
