package webhooks

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
)

// ErrBlockedAddress is returned by the dialer for an address in a private, loopback, link local or otherwise
// internal range.
var ErrBlockedAddress = errors.New("webhooks: address is not public")

// CheckURL is the rule for the address of an endpoint: the rule of the provider configuration (https, no credentials,
// a public host name or address) and in addition no query string or fragment, so no secret rides in an address that
// is logged and change logged. Authenticate the sender by the signature instead.
func CheckURL(raw string) error {
	if err := tenantconfig.CheckPublicURL(raw); err != nil {
		return err
	}
	u, err := url.Parse(raw)
	if err != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
		return errors.New("must not have a query string or fragment: the signature proves the sender")
	}
	return nil
}

var blockedPrefixes = func() []netip.Prefix {
	var out []netip.Prefix
	for _, s := range []string{"100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4", "64:ff9b::/96", "fc00::/7"} {
		out = append(out, netip.MustParsePrefix(s))
	}
	return out
}()

// publicAddress says whether an IP may be dialed.
func publicAddress(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsInterfaceLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	for _, p := range blockedPrefixes {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

// guardDial refuses to connect to a non public address. It runs on the address the name resolved to, right before
// the connection is made, so a name that points inside the platform (or flips there after the URL check, DNS
// rebinding) is stopped too.
func guardDial(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return ErrBlockedAddress
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !publicAddress(ip) {
		return ErrBlockedAddress
	}
	return nil
}

// NewClient is the HTTP client that sends deliveries: it dials public addresses only, follows no redirect (a 3xx is a
// failed delivery), uses no proxy and gives up after the timeout.
func NewClient(timeout time.Duration) *http.Client {
	d := &net.Dialer{Timeout: 5 * time.Second, Control: guardDial}
	return &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			Proxy:                 nil,
			DialContext:           func(ctx context.Context, n, a string) (net.Conn, error) { return d.DialContext(ctx, n, a) },
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: timeout,
			MaxIdleConns:          20,
			IdleConnTimeout:       30 * time.Second,
			DisableKeepAlives:     false,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
