package auth

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

// ErrInvalidEmail means a value cannot be the sign in email of a staff member.
var ErrInvalidEmail = errors.New("auth: invalid email address")

// ParseStaffEmail returns email in the form StaffLogin looks it up, or ErrInvalidEmail when it is not a bare
// address.
func ParseStaffEmail(email string) (string, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	a, err := mail.ParseAddress(email)
	if err != nil || a.Address != email || len(email) > 254 {
		return "", ErrInvalidEmail
	}
	return email, nil
}

// Staff is what FindStaff tells about a staff member.
type Staff struct {
	UUID   string
	Role   string
	Active bool
}

// FindStaff looks a staff member of the transaction's tenant up by an email from ParseStaffEmail. found is false
// when the tenant has none.
func FindStaff(ctx context.Context, tx pgx.Tx, email string) (s Staff, found bool, err error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Staff{}, false, db.ErrNoTenant
	}
	r, err := authdb.New(tx).GetStaffForLogin(ctx, authdb.GetStaffForLoginParams{TenantID: tenantID, Email: email})
	if errors.Is(err, pgx.ErrNoRows) {
		return Staff{}, false, nil
	}
	if err != nil {
		return Staff{}, false, fmt.Errorf("auth: load staff: %w", err)
	}
	return Staff{UUID: r.Uuid, Role: r.Role, Active: r.Active}, true, nil
}

// CreateStaff adds an active staff member to the transaction's tenant. email must come from ParseStaffEmail and
// passwordHash from HashPassword. It never changes an existing member: a taken email is an error.
func CreateStaff(ctx context.Context, tx pgx.Tx, email, role, passwordHash string) (string, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return "", db.ErrNoTenant
	}
	// A platform account is for platform staff only, so it never doubles as a shop account.
	if n, err := emailAccounts(ctx, authdb.New(tx), email); err != nil {
		return "", err
	} else if n.Platform > 0 {
		return "", ErrPlatformEmail
	}
	uuid, err := authdb.New(tx).InsertStaffUser(ctx, authdb.InsertStaffUserParams{
		TenantID: tenantID, Email: email, Role: role, PasswordHash: passwordHash})
	if err != nil {
		return "", fmt.Errorf("auth: insert staff: %w", err)
	}
	return uuid, nil
}
