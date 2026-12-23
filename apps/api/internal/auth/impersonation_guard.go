package auth

import "github.com/gofiber/fiber/v3"

// RefuseImpersonation answers 403 to a platform user acting as a shop. It goes on every route that makes or changes
// something that keeps working after the impersonation ends: keys, webhooks, provider credentials. Use it after
// RequireAuth.
func RefuseImpersonation(c fiber.Ctx) error { return ownAccountOnly(c) }
