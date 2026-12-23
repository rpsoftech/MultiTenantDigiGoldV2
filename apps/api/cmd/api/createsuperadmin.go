package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/wiring"
)

const createSuperAdminUsage = `usage: create-superadmin --email person@example.com --role god|support
For platform staff only, never a shop owner. The password is asked for on the terminal, or read from the first line of
standard input. Two factor is set up at the first sign in.`

// createSuperAdmin creates a platform account ("api create-superadmin"). It is how the first one comes to exist;
// later ones can also be created by a signed in god user.
func createSuperAdmin(ctx context.Context, cfg config.Config, args []string, stdin *os.File, stdout, stderr io.Writer) error {
	var email, role string
	fs := flag.NewFlagSet("create-superadmin", flag.ContinueOnError)
	// The flag package echoes what it cannot parse, which may be a password somebody tried to pass.
	fs.SetOutput(io.Discard)
	fs.StringVar(&email, "email", "", "")
	fs.StringVar(&role, "role", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || email == "" || role == "" {
		return errors.New(createSuperAdminUsage)
	}
	pool, err := db.Connect(ctx, cfg.DatabaseURL, cfg.DatabaseRole)
	if err != nil {
		return err
	}
	defer pool.Close()
	password, err := readSecret(stdin, stderr, "Password: ")
	if err != nil {
		return err
	}
	a, err := wiring.CreateSuperAdmin(ctx, pool, email, role, password, wiring.NewLogger(cfg))
	if errors.Is(err, auth.ErrWeakPassword) {
		return fmt.Errorf("the password needs at least %d characters; nothing was changed", auth.MinPasswordLength)
	}
	if err != nil {
		return err
	}
	fmt.Fprintf(stdout, "platform account created\nuuid:  %s\nemail: %s\nrole:  %s\n", a.UUID, a.Email, a.Role)
	return nil
}
