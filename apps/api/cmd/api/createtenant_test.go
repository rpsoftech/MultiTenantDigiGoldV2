package main

import (
	"bytes"
	"context"
	"os"
	"strings"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// pipe returns a standard input that is not a terminal and holds text.
func pipe(t *testing.T, text string) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })
	if _, err := w.WriteString(text); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return r
}

func TestCreateTenantArguments(t *testing.T) {
	const secret = "hunter2-hunter2"
	full := []string{"--name", "Shop", "--domain", "shop.example.com", "--owner-email", "owner@example.com"}
	for name, args := range map[string][]string{
		"nothing":             nil,
		"missing email":       full[:4],
		"password flag":       append([]string{"--password", secret}, full...),
		"password flag equal": append([]string{"--password=" + secret}, full...),
		"password argument":   append(append([]string{}, full...), secret),
	} {
		var out, errOut bytes.Buffer
		// The configuration has no database: a refusal must come before any connection.
		err := createTenant(context.Background(), config.Config{}, args, pipe(t, ""), &out, &errOut)
		if err == nil || !strings.HasPrefix(err.Error(), "usage:") {
			t.Errorf("%s: err = %v, want the usage text", name, err)
			continue
		}
		if all := err.Error() + out.String() + errOut.String(); strings.Contains(all, secret) {
			t.Errorf("%s: the password was echoed: %s", name, all)
		}
	}
}

func TestCreateTenantFromStandardInput(t *testing.T) {
	d := testutil.NewDB(t)
	cfg := config.Config{DatabaseURL: d.URL, DatabaseRole: "digigold_app"}
	args := []string{"--name", "Shop", "--domain", "shop.example.com", "--owner-email", "owner@example.com"}
	const password = "piped-owner-password"

	runIt := func(stdin string) (string, error) {
		var out, errOut bytes.Buffer
		err := createTenant(context.Background(), cfg, args, pipe(t, stdin), &out, &errOut)
		all := out.String() + errOut.String()
		if err != nil {
			all += err.Error()
		}
		if strings.Contains(all, password) {
			t.Fatalf("the password was printed: %s", all)
		}
		return out.String(), err
	}

	if _, err := runIt("short\n"); err == nil || !strings.Contains(err.Error(), "at least 10 characters") {
		t.Fatalf("short password: %v", err)
	}
	out, err := runIt(password + "\r\n")
	if err != nil || !strings.HasPrefix(out, "tenant created\n") || !strings.Contains(out, "domain: shop.example.com") {
		t.Fatalf("create: %q, %v", out, err)
	}
	// The repeat run reads nothing from standard input.
	out, err = runIt("")
	if err != nil || !strings.HasPrefix(out, "tenant already exists, nothing changed") {
		t.Fatalf("repeat: %q, %v", out, err)
	}
}

func TestReadPasswordKeepsSpaces(t *testing.T) {
	got, err := readPassword(pipe(t, "  two words and spaces  \nsecond line\n"), &bytes.Buffer{})
	if err != nil || got != "  two words and spaces  " {
		t.Fatalf("got %q, %v", got, err)
	}
	if got, err = readPassword(pipe(t, "no newline at all"), &bytes.Buffer{}); err != nil || got != "no newline at all" {
		t.Fatalf("got %q, %v", got, err)
	}
}

// The command is reached through run, as the binary is called: a command that is not dispatched starts a server.
func TestRunDispatchesCommands(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://nobody@127.0.0.1:1/none")
	if err := run([]string{"create-tenant"}); err == nil || !strings.HasPrefix(err.Error(), "usage:") {
		t.Fatalf("create-tenant: err = %v, want the usage text", err)
	}
	if err := run([]string{"create-tenat"}); err == nil || !strings.HasPrefix(err.Error(), "unknown command") {
		t.Fatalf("mistyped command: err = %v", err)
	}
}
