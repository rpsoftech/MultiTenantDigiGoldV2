// Package tenantconfig stores the credentials each tenant uses with its payment, messaging and ERP providers.
// Credentials are sealed with internal/secretbox before they reach the database, can be set, rotated and revoked by
// tenant staff, and are never returned by the API: the only readable parts are a masked hint and the time of the
// last change.
//
// Resolution happens at use time. A messaging kind (whatsapp, sms, email) falls back to the platform default tenant
// when the tenant has no configuration of its own; payment, ERP and vendor never do, because a fallback would send a
// tenant's customer money or stock data through someone else's account.
package tenantconfig

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strings"
)

// Kind is the type of provider a configuration is for. A tenant has at most one configuration per kind.
type Kind string

// The kinds. They match the check constraint of provider_configs.
const (
	KindPayment  Kind = "payment"
	KindWhatsApp Kind = "whatsapp"
	KindSMS      Kind = "sms"
	KindEmail    Kind = "email"
	KindERP      Kind = "erp"
	// KindVendor is the shop's signing credential at the vendor platform, used to buy what it sells.
	KindVendor Kind = "vendor"
)

// Kinds lists every kind.
var Kinds = []Kind{KindPayment, KindWhatsApp, KindSMS, KindEmail, KindERP, KindVendor}

// Valid reports whether k is a known kind.
func (k Kind) Valid() bool {
	for _, x := range Kinds {
		if x == k {
			return true
		}
	}
	return false
}

// Messaging reports whether k may fall back to the platform default tenant. Only these kinds do.
func (k Kind) Messaging() bool {
	return k == KindWhatsApp || k == KindSMS || k == KindEmail
}

// Schema says which credential fields a provider takes. Unknown fields are refused, so a typo is an error and a
// client cannot park arbitrary data in the table.
type Schema struct {
	Required []string
	Optional []string
	// HintField is the field whose last characters make the masked hint. Empty means no hint.
	HintField string
}

// schemas lists the providers a tenant can configure, per kind. A provider that is not here is refused.
var schemas = map[Kind]map[string]Schema{
	KindWhatsApp: {
		"whatsapp_cloud":   {Required: []string{"phone_number_id", "access_token", "app_secret"}, HintField: "access_token"},
		"whatsapp_gateway": {Required: []string{"base_url", "token"}, HintField: "token"},
	},
	KindEmail: {
		"smtp": {Required: []string{"host", "from"}, Optional: []string{"port", "username", "password"}, HintField: "password"},
	},
	KindSMS: {},
	KindPayment: {
		"razorpay": {Required: []string{"key_id", "key_secret"}, Optional: []string{"webhook_secret"}, HintField: "key_id"},
	},
	KindVendor: {
		"vendor_platform": {Required: []string{"key_id", "secret"}, HintField: "key_id"},
	},
	KindERP: {
		"jwelly": {Required: []string{"base_url", "api_key"}, HintField: "api_key"},
	},
}

// Providers lists the provider names that can be configured for a kind, sorted.
func Providers(k Kind) []string {
	out := make([]string, 0, len(schemas[k]))
	for n := range schemas[k] {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

// Errors returned by validation and by the service. Their text never includes a credential value.
var (
	ErrBadKind     = errors.New("tenantconfig: unknown kind")
	ErrBadProvider = errors.New("tenantconfig: provider is not available for this kind")
	ErrBadField    = errors.New("tenantconfig: bad credential field")
	// ErrNotConfigured is wrapped by NotConfiguredError.
	ErrNotConfigured = errors.New("tenantconfig: provider not configured")
	// ErrNotFound is returned when there is nothing to revoke.
	ErrNotFound = errors.New("tenantconfig: no active configuration")
)

// NotConfiguredError is returned by Resolve when the tenant has no usable configuration and no fallback applies.
// For KindPayment this is the normal answer of a tenant that has not set up its own gateway: it cannot take online
// payments.
type NotConfiguredError struct{ Kind Kind }

func (e *NotConfiguredError) Error() string {
	return fmt.Sprintf("tenantconfig: no %s provider is configured for this tenant", e.Kind)
}

// Is makes errors.Is(err, ErrNotConfigured) true.
func (e *NotConfiguredError) Is(target error) bool { return target == ErrNotConfigured }

// Validate checks kind, provider and credential fields and returns the masked hint. It does not echo values.
func Validate(kind Kind, provider string, c Creds) (hint string, err error) {
	if !kind.Valid() {
		return "", ErrBadKind
	}
	s, ok := schemas[kind][provider]
	if !ok {
		return "", fmt.Errorf("%w: %s (available: %s)", ErrBadProvider, provider, strings.Join(Providers(kind), ", "))
	}
	allowed := map[string]bool{}
	for _, f := range s.Required {
		allowed[f] = true
		if strings.TrimSpace(c[f]) == "" {
			return "", fmt.Errorf("%w: %q is required", ErrBadField, f)
		}
	}
	for _, f := range s.Optional {
		allowed[f] = true
	}
	for f, v := range c {
		if !allowed[f] {
			return "", fmt.Errorf("%w: %q is not a field of %s", ErrBadField, f, provider)
		}
		if len(v) > 4096 {
			return "", fmt.Errorf("%w: %q is too long", ErrBadField, f)
		}
		if strings.HasSuffix(f, "_url") {
			if err := checkURL(v); err != nil {
				return "", fmt.Errorf("%w: %q %v", ErrBadField, f, err)
			}
		}
	}
	return hintOf(c[s.HintField]), nil
}

// hintOf shows the last four characters of a long enough value, otherwise nothing but stars. A short value gives
// away too much of itself.
func hintOf(v string) string {
	if v == "" {
		return ""
	}
	if len(v) < 12 {
		return "****"
	}
	return "****" + v[len(v)-4:]
}

// checkURL accepts only an https address of a public host. The server calls these addresses with the tenant's
// credentials, so a tenant must not be able to aim it at the platform's own network (localhost, private ranges, cloud
// metadata). It looks at the written host only: names that resolve to private addresses are the job of the network
// egress rules of the deployment.
func checkURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return errors.New("must be an https address without credentials in it")
	}
	// A trailing dot names the same host ("localhost." is localhost), so it is dropped before the checks.
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".local") ||
		strings.HasSuffix(host, ".internal") || !strings.Contains(host, ".") && net.ParseIP(host) == nil {
		return errors.New("must be a public host name")
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() ||
		ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()) {
		return errors.New("must be a public host")
	}
	return nil
}

// CheckPublicURL is the address rule of this package for other modules that call a tenant's addresses (webhooks):
// https, no credentials in the address, a public host name or address.
func CheckPublicURL(raw string) error { return checkURL(raw) }
