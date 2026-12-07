package eventstest

import (
	"context"
	"regexp"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	sixDigits  = regexp.MustCompile(`\b\d{6}\b`)
	secretName = regexp.MustCompile(`(?i)"[^"]*(otp|code|password|passwd|token|secret|aadhaar|aadhar|pan|api_?key)[^"]*"\s*:`)
)

// Leaks reports what in one payload looks like a secret: a known secret value, a six digit number (a one time
// code), or a field named like a secret.
func Leaks(payload string, secrets ...string) []string {
	var out []string
	for _, s := range secrets {
		if s != "" && strings.Contains(payload, s) {
			out = append(out, "contains a known secret value")
			break
		}
	}
	if m := sixDigits.FindString(payload); m != "" {
		out = append(out, "contains a six digit number")
	}
	if m := secretName.FindString(payload); m != "" {
		out = append(out, "has a field named "+m)
	}
	return out
}

// AssertNoSecrets reads every event payload in the database and fails the test when one holds a secret: the given
// values (codes, tokens, passwords the test used), a six digit number, or a secret looking field name.
func AssertNoSecrets(t testing.TB, admin *pgxpool.Pool, secrets ...string) {
	t.Helper()
	rows, err := admin.Query(context.Background(), `SELECT uuid::text, event_type, payload::text FROM events`)
	if err != nil {
		t.Errorf("scan events: %v", err)
		return
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var id, typ, payload string
		if err := rows.Scan(&id, &typ, &payload); err != nil {
			t.Errorf("scan events: %v", err)
			return
		}
		n++
		for _, leak := range Leaks(payload, secrets...) {
			t.Errorf("event %s (%s) %s: %s", id, typ, leak, payload)
		}
	}
}
