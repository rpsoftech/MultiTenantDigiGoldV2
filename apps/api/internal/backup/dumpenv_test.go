package backup

import (
	"slices"
	"testing"
)

func TestPgEnvPassesTheCAFile(t *testing.T) {
	env, err := pgEnv("postgres://u:p@db.example.in:5432/x?sslmode=verify-full&sslrootcert=/etc/ca.pem")
	if err != nil || !slices.Contains(env, "PGSSLMODE=verify-full") || !slices.Contains(env, "PGSSLROOTCERT=/etc/ca.pem") {
		t.Fatalf("%v", err)
	}
}
