package apikeys

import (
	"errors"
	"fmt"
	"sort"
)

// Scopes a key can hold. A route names the scope it needs (RequireScope); a key without it gets 403.
const (
	// ScopeWebhooksRead lets a key read webhook endpoints and the delivery log.
	ScopeWebhooksRead = "webhooks:read"
	// ScopeWebhooksWrite lets a key re-send a delivery.
	ScopeWebhooksWrite = "webhooks:write"
)

// AllScopes is the catalogue, for validation and for the docs.
var AllScopes = []string{ScopeWebhooksRead, ScopeWebhooksWrite}

// ErrBadScope means a scope that is not in the catalogue, or no scope at all.
var ErrBadScope = errors.New("apikeys: unknown or missing scope")

// NormalizeScopes validates, sorts and de-duplicates the scopes of a new key.
func NormalizeScopes(in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, ErrBadScope
	}
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, s := range in {
		known := false
		for _, k := range AllScopes {
			known = known || k == s
		}
		if !known {
			return nil, fmt.Errorf("%w: %q", ErrBadScope, s)
		}
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.Strings(out)
	return out, nil
}

func (k Principal) has(scope string) bool {
	for _, s := range k.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}
