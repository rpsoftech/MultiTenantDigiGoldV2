package wiring

import (
	"fmt"
	"log/slog"
	"strings"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
)

// staffTOTPConfig builds the auth settings, including the second factor for staff. TOTP secrets are sealed with the
// same master keys as the provider credentials (SECRETS_KEYS). Which roles must use a code comes from
// STAFF_TOTP_ROLES: empty means the owner role when master keys exist, and no role without them (with a warning);
// "none" turns it off on purpose. Naming a role without master keys is a configuration error, because those staff
// could never sign in.
func staffTOTPConfig(cfg config.Config, log *slog.Logger) (auth.Config, error) {
	out := auth.Config{Secret: []byte(cfg.AuthSecret)}
	if cfg.Secrets.Keys != "" {
		keys, err := secretbox.ParseKeys(cfg.Secrets.Keys, cfg.Secrets.Active)
		if err != nil {
			return out, fmt.Errorf("SECRETS_KEYS: %w", err)
		}
		out.Keys = keys
	}
	spec := cfg.StaffTOTPRoles
	switch spec {
	case "none":
		log.Warn("STAFF_TOTP_ROLES=none: staff sign in needs no second factor")
		return out, nil
	case "":
		if out.Keys == nil {
			log.Warn("SECRETS_KEYS is not set: staff two factor sign in is off")
			return out, nil
		}
		spec = auth.RoleOwner
	}
	if out.Keys == nil {
		return out, fmt.Errorf("STAFF_TOTP_ROLES is set but SECRETS_KEYS is not: the second factor secrets cannot be sealed")
	}
	for _, r := range strings.Split(spec, ",") {
		r = strings.TrimSpace(r)
		switch r {
		case auth.RoleOwner, auth.RoleCounterStaff, auth.RoleAccountant:
			out.TOTPRequiredRoles = append(out.TOTPRequiredRoles, r)
		default:
			return out, fmt.Errorf("STAFF_TOTP_ROLES: unknown role %q", r)
		}
	}
	return out, nil
}
