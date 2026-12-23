package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/wiring"
	"golang.org/x/term"
)

const createTenantUsage = `usage: create-tenant --name "Shop name" --domain shop.example.com --owner-email owner@example.com
The owner password is asked for on the terminal, or read from the first line of standard input. It has no flag.`

// createTenant creates a tenant, its primary domain and its owner staff user ("api create-tenant").
func createTenant(ctx context.Context, cfg config.Config, args []string, stdin *os.File, stdout, stderr io.Writer) error {
	var in wiring.NewTenant
	fs := flag.NewFlagSet("create-tenant", flag.ContinueOnError)
	// The flag package echoes what it cannot parse, which may be a password somebody tried to pass.
	fs.SetOutput(io.Discard)
	fs.StringVar(&in.Name, "name", "", "")
	fs.StringVar(&in.Domain, "domain", "", "")
	fs.StringVar(&in.OwnerEmail, "owner-email", "", "")
	if err := fs.Parse(args); err != nil || fs.NArg() > 0 || in.Name == "" || in.Domain == "" || in.OwnerEmail == "" {
		return errors.New(createTenantUsage)
	}

	pool, err := db.Connect(ctx, cfg.DatabaseURL, cfg.DatabaseRole)
	if err != nil {
		return err
	}
	defer pool.Close()

	out, err := wiring.CreateTenant(ctx, pool, in, func() (string, error) { return readPassword(stdin, stderr) })
	if errors.Is(err, auth.ErrWeakPassword) {
		return fmt.Errorf("the password needs at least %d characters; nothing was changed", auth.MinPasswordLength)
	}
	if err != nil {
		return err
	}
	if out.Existed {
		fmt.Fprintln(stdout, "tenant already exists, nothing changed (the password is as it was)")
		if !out.OwnerActive {
			fmt.Fprintln(stdout, "warning: the owner account is inactive and cannot sign in")
		}
	} else {
		fmt.Fprintln(stdout, "tenant created")
	}
	fmt.Fprintf(stdout, "tenant: %s\ndomain: %s\nowner:  %s\n", out.TenantUUID, out.Domain, out.OwnerEmail)
	return nil
}

// readPassword asks twice without echo on a terminal, and otherwise reads one line.
func readPassword(stdin *os.File, prompt io.Writer) (string, error) {
	return readSecret(stdin, prompt, "Owner password: ")
}

// readSecret is readPassword with the wording of the first prompt.
func readSecret(stdin *os.File, prompt io.Writer, first string) (string, error) {
	fd := int(stdin.Fd())
	if !term.IsTerminal(fd) {
		line, err := bufio.NewReader(stdin).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			return "", fmt.Errorf("read password: %w", err)
		}
		return strings.TrimRight(line, "\r\n"), nil
	}
	var typed [2]string
	for i, label := range []string{first, "Repeat password: "} {
		fmt.Fprint(prompt, label)
		b, err := term.ReadPassword(fd)
		fmt.Fprintln(prompt)
		if err != nil {
			return "", fmt.Errorf("read password: %w", err)
		}
		typed[i] = string(b)
	}
	if typed[0] != typed[1] {
		return "", errors.New("the passwords differ; nothing was changed")
	}
	return typed[0], nil
}
