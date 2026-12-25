package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

// Staff management errors.
var (
	ErrEmailTaken  = errors.New("auth: email already used")
	ErrChangeSelf  = errors.New("auth: own account cannot be changed here")
	ErrInvalidRole = errors.New("auth: unknown role")
)

// Member is a staff account as the owner sees it. It never carries a secret.
type Member struct {
	UUID      string    `json:"uuid"`
	Email     string    `json:"email"`
	Role      string    `json:"role"`
	Active    bool      `json:"active"`
	TwoFactor bool      `json:"two_factor"`
	CreatedAt time.Time `json:"created_at"`
}

// MemberChange is what the owner changes on an account. A nil field stays as it is.
type MemberChange struct {
	Role     *string
	Active   *bool
	Password *string
}

func validRole(r string) bool { return r == RoleOwner || r == RoleCounterStaff || r == RoleAccountant }

// ListStaff returns every staff account of the tenant, oldest first.
func (s *Service) ListStaff(ctx context.Context) ([]Member, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	out := []Member{}
	err := s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := authdb.New(tx).ListStaff(ctx, tenantID)
		if err != nil {
			return fmt.Errorf("auth: list staff: %w", err)
		}
		for _, r := range rows {
			out = append(out, Member{UUID: r.Uuid, Email: r.Email, Role: r.Role, Active: r.Active,
				TwoFactor: r.TwoFactor, CreatedAt: r.CreatedAt})
		}
		return nil
	})
	return out, err
}

// ownerTx runs fn after checking, under a lock on the tenant's owners, that the caller is still an active owner. A
// platform user acting as the shop is refused: staff accounts outlive the impersonation.
func (s *Service) ownerTx(ctx context.Context, p Principal, fn func(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time) error) error {
	if p.Type != SubjectStaff || p.Role != RoleOwner || p.Impersonation != nil {
		return ErrForbidden
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	return s.db.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		owners, err := authdb.New(tx).LockOwners(ctx, tenantID)
		if err != nil {
			return fmt.Errorf("auth: lock owners: %w", err)
		}
		for _, o := range owners {
			if o.ID == p.StaffID && o.Active {
				return fn(ctx, tx, tenantID, s.Now())
			}
		}
		return ErrForbidden
	})
}

// AddStaff creates an active account. email, role and password are checked here.
func (s *Service) AddStaff(ctx context.Context, p Principal, email, role, password string, m Meta) (Member, error) {
	email, err := ParseStaffEmail(email)
	if err != nil {
		return Member{}, err
	}
	if !validRole(role) {
		return Member{}, ErrInvalidRole
	}
	hash, err := HashPassword(password)
	if err != nil {
		return Member{}, err
	}
	var out Member
	err = s.ownerTx(ctx, p, func(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time) error {
		// A platform account never doubles as a shop account. The owner is told only that the address is taken.
		if n, err := emailAccounts(ctx, authdb.New(tx), email); err != nil {
			return err
		} else if n.Platform > 0 {
			return ErrEmailTaken
		}
		r, err := authdb.New(tx).InsertStaffMember(ctx, authdb.InsertStaffMemberParams{
			TenantID: tenantID, Email: email, Role: role, PasswordHash: hash})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrEmailTaken
		}
		if err != nil {
			return fmt.Errorf("auth: add staff: %w", err)
		}
		out = Member{UUID: r.Uuid, Email: email, Role: role, Active: true, CreatedAt: r.CreatedAt}
		return s.auditStaff(ctx, tx, now, tenantID, p, "staff_created", r.ID, m.IP, map[string]any{"staff": r.Uuid, "role": role})
	})
	return out, err
}

// ChangeStaff changes the role, the active flag or the password of another account. Every change signs the member
// out everywhere. An owner cannot change their own account, so a shop can never be left without an active owner.
func (s *Service) ChangeStaff(ctx context.Context, p Principal, staffUUID string, c MemberChange, m Meta) (Member, error) {
	if c.Role != nil && !validRole(*c.Role) {
		return Member{}, ErrInvalidRole
	}
	var hash *string
	if c.Password != nil {
		h, err := HashPassword(*c.Password)
		if err != nil {
			return Member{}, err
		}
		hash = &h
	}
	var out Member
	err := s.ownerTx(ctx, p, func(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time) error {
		q := authdb.New(tx)
		cur, err := s.otherMember(ctx, tx, tenantID, p, staffUUID)
		if err != nil {
			return err
		}
		role, active := cur.Role, cur.Active
		detail := map[string]any{"staff": cur.Uuid}
		if c.Role != nil && *c.Role != role {
			detail["role_from"], detail["role_to"] = role, *c.Role
			role = *c.Role
		}
		if c.Active != nil && *c.Active != active {
			detail["active_from"], detail["active_to"] = active, *c.Active
			active = *c.Active
		}
		if hash != nil {
			detail["password_reset"] = true
		}
		out = Member{UUID: cur.Uuid, Email: cur.Email, Role: role, Active: active, TwoFactor: cur.TwoFactor, CreatedAt: cur.CreatedAt}
		if len(detail) == 1 {
			return nil // nothing differs, so a retry neither signs out nor audits again
		}
		if err := q.UpdateStaffMember(ctx, authdb.UpdateStaffMemberParams{
			TenantID: tenantID, ID: cur.ID, Role: role, Active: active, PasswordHash: hash}); err != nil {
			return fmt.Errorf("auth: change staff: %w", err)
		}
		if err := s.signOutStaff(ctx, tx, tenantID, now, cur.ID, "staff_changed"); err != nil {
			return err
		}
		return s.auditStaff(ctx, tx, now, tenantID, p, "staff_changed", cur.ID, m.IP, detail)
	})
	return out, err
}

// ResetStaffTOTP removes another member's authenticator and recovery codes, for a lost phone. An owner enrols
// again at the next sign in.
func (s *Service) ResetStaffTOTP(ctx context.Context, p Principal, staffUUID string, m Meta) error {
	return s.ownerTx(ctx, p, func(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time) error {
		q := authdb.New(tx)
		cur, err := s.otherMember(ctx, tx, tenantID, p, staffUUID)
		if err != nil {
			return err
		}
		n, err := q.DeleteStaffTOTP(ctx, authdb.DeleteStaffTOTPParams{TenantID: tenantID, StaffID: cur.ID})
		if err != nil {
			return fmt.Errorf("auth: reset two factor: %w", err)
		}
		if n == 0 {
			return ErrNotEnrolled
		}
		if err := q.DeleteStaffRecoveryCodes(ctx, authdb.DeleteStaffRecoveryCodesParams{TenantID: tenantID, StaffID: cur.ID}); err != nil {
			return fmt.Errorf("auth: delete recovery codes: %w", err)
		}
		if err := s.signOutStaff(ctx, tx, tenantID, now, cur.ID, "two_factor_reset"); err != nil {
			return err
		}
		return s.auditStaff(ctx, tx, now, tenantID, p, "staff_totp_reset", cur.ID, m.IP, map[string]any{"staff": cur.Uuid})
	})
}

func (s *Service) otherMember(ctx context.Context, tx pgx.Tx, tenantID int64, p Principal, staffUUID string) (authdb.GetStaffMemberForUpdateRow, error) {
	cur, err := authdb.New(tx).GetStaffMemberForUpdate(ctx, authdb.GetStaffMemberForUpdateParams{TenantID: tenantID, StaffUuid: staffUUID})
	if errors.Is(err, pgx.ErrNoRows) {
		return cur, ErrNotFound
	}
	if err != nil {
		return cur, fmt.Errorf("auth: load staff: %w", err)
	}
	if cur.ID == p.StaffID {
		return cur, ErrChangeSelf
	}
	return cur, nil
}

// signOutStaff ends the member's sessions and any half finished two step sign in.
func (s *Service) signOutStaff(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time, staffID int64, reason string) error {
	q := authdb.New(tx)
	if _, err := q.RevokeStaffSessions(ctx, authdb.RevokeStaffSessionsParams{
		TenantID: tenantID, StaffID: staffID, Reason: reason, Now: now}); err != nil {
		return fmt.Errorf("auth: revoke sessions: %w", err)
	}
	if err := q.ConsumeStaffMFAChallenges(ctx, authdb.ConsumeStaffMFAChallengesParams{TenantID: tenantID, StaffID: staffID, Now: now}); err != nil {
		return fmt.Errorf("auth: end sign ins: %w", err)
	}
	return nil
}

func (s *Service) auditStaff(ctx context.Context, tx pgx.Tx, now time.Time, tenantID int64, p Principal, action string,
	staffID int64, ip string, detail map[string]any) error {
	raw, err := json.Marshal(detail)
	if err != nil {
		return fmt.Errorf("auth: audit detail: %w", err)
	}
	entity := "staff_user"
	if err := authdb.New(tx).InsertAuditLog(ctx, authdb.InsertAuditLogParams{
		TenantID: tenantID, ActorType: SubjectStaff, ActorID: &p.StaffID, Action: action, Entity: &entity,
		EntityID: &staffID, Ip: ip, Detail: raw, CreatedAt: now}); err != nil {
		return fmt.Errorf("auth: audit: %w", err)
	}
	return nil
}
