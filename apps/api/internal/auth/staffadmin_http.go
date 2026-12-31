package auth

import (
	"errors"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
)

// registerStaffAdmin mounts the owner's staff management on the tenant scoped /v1 router.
//
//	GET   /admin/staff                     every account of the shop
//	POST  /admin/staff                     add one
//	PATCH /admin/staff/:uuid               role, active flag, password
//	POST  /admin/staff/:uuid/reset-totp    remove a lost authenticator
func registerStaffAdmin(r fiber.Router, s *Service) {
	g := r.Group("/admin/staff", s.RequireAuth(), s.RequireRole(RoleOwner))
	g.Get("", func(c fiber.Ctx) error {
		list, err := s.ListStaff(c.Context())
		if err != nil {
			return s.failStaff(c, err)
		}
		noStore(c)
		return c.JSON(fiber.Map{"items": list})
	})
	g.Post("", func(c fiber.Ctx) error {
		var in struct {
			Email    string `json:"email"`
			Role     string `json:"role"`
			Password string `json:"password"`
		}
		if c.Bind().JSON(&in) != nil || in.Email == "" || in.Role == "" || in.Password == "" {
			return bad(c)
		}
		p, _ := PrincipalFrom(c.Context())
		m, err := s.AddStaff(c.Context(), p, in.Email, in.Role, in.Password, meta(c))
		if err != nil {
			return s.failStaff(c, err)
		}
		return c.Status(fiber.StatusCreated).JSON(m)
	})
	g.Patch("/:uuid", func(c fiber.Ctx) error {
		var in struct {
			Role     *string `json:"role"`
			Active   *bool   `json:"active"`
			Password *string `json:"password"`
		}
		if c.Bind().JSON(&in) != nil || (in.Role == nil && in.Active == nil && in.Password == nil) {
			return bad(c)
		}
		id := c.Params("uuid")
		if !validUUID(id) {
			return s.failStaff(c, ErrNotFound)
		}
		p, _ := PrincipalFrom(c.Context())
		m, err := s.ChangeStaff(c.Context(), p, id, MemberChange{Role: in.Role, Active: in.Active, Password: in.Password}, meta(c))
		if err != nil {
			return s.failStaff(c, err)
		}
		return c.JSON(m)
	})
	g.Post("/:uuid/reset-totp", func(c fiber.Ctx) error {
		id := c.Params("uuid")
		if !validUUID(id) {
			return s.failStaff(c, ErrNotFound)
		}
		p, _ := PrincipalFrom(c.Context())
		if err := s.ResetStaffTOTP(c.Context(), p, id, meta(c)); err != nil {
			return s.failStaff(c, err)
		}
		return c.SendStatus(fiber.StatusNoContent)
	})
}

func (s *Service) failStaff(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, ErrInvalidEmail):
		return httpx.Error(c, fiber.StatusBadRequest, "invalid_email", "enter a valid email address")
	case errors.Is(err, ErrInvalidRole):
		return httpx.Error(c, fiber.StatusBadRequest, "invalid_role", "role must be owner, counter_staff or accountant")
	case errors.Is(err, ErrWeakPassword):
		return httpx.Error(c, fiber.StatusBadRequest, "weak_password", "the password needs at least 10 characters")
	case errors.Is(err, ErrEmailTaken):
		return httpx.Error(c, fiber.StatusConflict, "email_taken", "a staff account already uses this email")
	case errors.Is(err, ErrChangeSelf):
		return httpx.Error(c, fiber.StatusConflict, "cannot_change_self", "another owner has to change your account")
	}
	return s.fail(c, err)
}
