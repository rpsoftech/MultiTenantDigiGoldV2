package backup

import (
	"context"
	"slices"
	"strings"
	"testing"
)

func TestPgEnvPassesTheCAFile(t *testing.T) {
	env, err := pgEnv("postgres://u:p@db.example.in:5432/x?sslmode=verify-full&sslrootcert=/etc/ca.pem")
	if err != nil || !slices.Contains(env, "PGSSLMODE=verify-full") || !slices.Contains(env, "PGSSLROOTCERT=/etc/ca.pem") {
		t.Fatalf("%v", err)
	}
}

// A url without a database name would empty whatever database the role connects to by default. It must be refused
// before anything runs, so the check needs no server and no pg_restore.
func TestPgRestoreNeedsADatabaseName(t *testing.T) {
	for _, u := range []string{"postgres://u:p@localhost:5432", "postgres://u:p@localhost:5432/", "postgres://u:p@localhost?sslmode=disable"} {
		_, err := PgRestore{Bin: "no-such-binary", ScratchURL: u}.Check(context.Background(), []byte("x"))
		if err == nil || !strings.Contains(err.Error(), "database name") {
			t.Errorf("%s: %v", u, err)
		}
	}
}
