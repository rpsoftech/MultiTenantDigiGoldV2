package tenancy

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"time"
)

var (
	// ErrNotPointing means the domain does not lead to the platform (also when it has no address at all).
	ErrNotPointing = errors.New("tenancy: the domain does not point to the platform")
	// ErrLookupFailed means the answer could not be had. Trying again may work.
	ErrLookupFailed = errors.New("tenancy: the domain lookup failed")
	// ErrNoTarget means nothing says where a domain must point, so no domain can be verified.
	ErrNoTarget = errors.New("tenancy: no address is configured for domains to point to")
)

const defaultLookupTimeout = 5 * time.Second

// HostLookup finds the addresses of a host name. *net.Resolver is one. Tests use a fake.
type HostLookup interface {
	LookupHost(ctx context.Context, host string) ([]string, error)
}

// DomainPolicy says which names are the platform's own and where a shop's domain must point.
type DomainPolicy struct {
	// PlatformDomain is the platform's own domain (PLATFORM_DOMAIN). No shop can add it.
	PlatformDomain string
	// Targets are the host names and IP addresses a shop's domain must lead to. Empty means PlatformDomain.
	Targets []string
	Lookup  HostLookup    // nil means the system resolver
	Timeout time.Duration // of one verification, 5 seconds when zero
}

func (p DomainPolicy) targets() []string {
	if len(p.Targets) > 0 {
		return p.Targets
	}
	if p.PlatformDomain != "" {
		return []string{p.PlatformDomain}
	}
	return nil
}

// IsTarget reports whether domain is a name that shops point their domains at. It is the platform's, never a shop's.
func (p DomainPolicy) IsTarget(domain string) bool {
	return slices.ContainsFunc(p.Targets, func(t string) bool { return NormalizeHost(t) == domain })
}

// Reserved reports whether domain is the platform's own, so that no shop can add it. Its subdomains are free.
func (p DomainPolicy) Reserved(domain string) bool {
	return (p.PlatformDomain != "" && NormalizeHost(p.PlatformDomain) == domain) || p.IsTarget(domain)
}

// Verify checks that every address of domain is one of the platform's: an address elsewhere would get part of the
// shop's visitors. It calls the network, so it must never run inside a database transaction.
func (p DomainPolicy) Verify(ctx context.Context, domain string) error {
	targets := p.targets()
	if len(targets) == 0 {
		return ErrNoTarget
	}
	lookup := p.Lookup
	if lookup == nil {
		lookup = net.DefaultResolver
	}
	timeout := p.Timeout
	if timeout <= 0 {
		timeout = defaultLookupTimeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	ours := map[netip.Addr]bool{}
	var missed error // a target that could not be looked up
	for _, t := range targets {
		if a, err := netip.ParseAddr(t); err == nil {
			ours[a.Unmap()] = true
			continue
		}
		addrs, err := lookup.LookupHost(ctx, NormalizeHost(t))
		if err != nil {
			missed = fmt.Errorf("%w: target %s: %w", ErrLookupFailed, t, err)
			continue
		}
		for _, s := range addrs {
			if a, err := netip.ParseAddr(s); err == nil {
				ours[a.Unmap()] = true
			}
		}
	}

	addrs, err := lookup.LookupHost(ctx, domain)
	var dns *net.DNSError
	switch {
	case errors.As(err, &dns) && dns.IsNotFound:
		return ErrNotPointing
	case err != nil:
		return fmt.Errorf("%w: %w", ErrLookupFailed, err)
	case len(addrs) == 0:
		return ErrNotPointing
	}
	for _, s := range addrs {
		if a, err := netip.ParseAddr(s); err != nil || !ours[a.Unmap()] {
			// Without every target's addresses this cannot be told apart from a domain that points here.
			if missed != nil {
				return missed
			}
			return ErrNotPointing
		}
	}
	return nil
}
