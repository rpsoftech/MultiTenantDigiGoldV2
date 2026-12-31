package counter

import (
	"errors"
	"math"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// walkInRoutes mounts the two steps that add a walk-in customer. They move no money, so they take no idempotency key:
// the phone number is unique in the shop and a code works once. A lapsed or suspended shop is refused by the tenant
// middleware, as for every write.
//
//	POST /counter/customers                send the code, or return the account the number has
//	POST /counter/customers/:uuid/confirm  enter the customer's code and create the account
func walkInRoutes(r fiber.Router, w *WalkIns, a *auth.Service) {
	h := handlers{svc: w.Service, log: w.Log}
	g := r.Group("/counter/customers", a.RequireAuth(), a.RequireRole(auth.RoleOwner, auth.RoleCounterStaff))
	g.Post("", func(c fiber.Ctx) error {
		var in struct {
			Phone     string `json:"phone"`
			FirstName string `json:"first_name"`
			LastName  string `json:"last_name"`
		}
		if c.Bind().JSON(&in) != nil || in.Phone == "" {
			return txhttp.BadBody(c)
		}
		out, err := w.Request(c.Context(), principal(c), in.Phone, in.FirstName, in.LastName, meta(c))
		if err != nil {
			return h.failWalkIn(c, err)
		}
		c.Set("Cache-Control", "no-store")
		if out.Customer != nil {
			return c.JSON(customerJSON{Status: "existing", Customer: out.Customer})
		}
		return c.Status(fiber.StatusAccepted).JSON(customerJSON{Status: "code_sent", RequestUUID: out.RequestUUID, ExpiresAt: &out.ExpiresAt})
	})
	g.Post("/:uuid/confirm", func(c fiber.Ctx) error {
		var in struct {
			OTP string `json:"otp"`
		}
		if c.Bind().JSON(&in) != nil || in.OTP == "" {
			return txhttp.BadBody(c)
		}
		out, err := w.Confirm(c.Context(), principal(c), c.Params("uuid"), in.OTP, meta(c))
		if err != nil {
			return h.failWalkIn(c, err)
		}
		c.Set("Cache-Control", "no-store")
		if !out.Created {
			return c.JSON(customerJSON{Status: "existing", Customer: out.Customer})
		}
		return c.Status(fiber.StatusCreated).JSON(customerJSON{Status: "added", Customer: out.Customer})
	})
}

type customerJSON struct {
	Status      string              `json:"status"`
	Customer    *auth.CustomerMatch `json:"customer,omitempty"`
	RequestUUID string              `json:"request_uuid,omitempty"`
	ExpiresAt   *time.Time          `json:"expires_at,omitempty"`
}

func meta(c fiber.Ctx) auth.Meta { return auth.Meta{IP: c.IP(), UserAgent: c.Get("User-Agent")} }

// failWalkIn maps the errors of the walk-in steps and leaves the rest to fail.
func (h handlers) failWalkIn(c fiber.Ctx, err error) error {
	var limited *auth.RateLimitedError
	switch {
	case errors.As(err, &limited):
		c.Set("Retry-After", strconv.Itoa(max(int(math.Ceil(limited.RetryAfter.Seconds())), 1)))
		return httpx.Error(c, fiber.StatusTooManyRequests, "rate_limited", "too many attempts, try again later")
	case errors.Is(err, auth.ErrInvalidPhone):
		return httpx.Error(c, fiber.StatusBadRequest, "invalid_phone", "enter a valid 10 digit mobile number")
	case errors.Is(err, auth.ErrBadName):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrOTPExpired):
		return httpx.Error(c, fiber.StatusGone, "otp_expired", "the code expired, send a new one")
	case errors.Is(err, ErrOTPLocked):
		return httpx.Error(c, fiber.StatusTooManyRequests, "otp_locked", "too many wrong codes, send a new one")
	}
	return h.fail(c, err)
}
