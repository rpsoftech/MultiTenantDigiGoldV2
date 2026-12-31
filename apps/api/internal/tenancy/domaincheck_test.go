package tenancy_test

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
)

// lookup answers from a fixed set. A name with no entry does not exist; a nil entry is a server that fails.
type lookup map[string][]string

func (l lookup) LookupHost(_ context.Context, host string) ([]string, error) {
	a, ok := l[host]
	switch {
	case !ok:
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	case a == nil:
		return nil, &net.DNSError{Err: "server misbehaving", Name: host, IsTemporary: true}
	}
	return a, nil
}

// silent never answers until the context ends.
type silent struct{}

func (silent) LookupHost(ctx context.Context, _ string) ([]string, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestDomainPointsAtThePlatform(t *testing.T) {
	dns := lookup{
		"edge.test": {"192.0.2.10", "2001:db8::10"}, "ok.test": {"192.0.2.10"}, "both.test": {"2001:db8::10", "192.0.2.10"},
		"mapped.test": {"::ffff:192.0.2.10"}, "given.test": {"192.0.2.99"}, "other.test": {"198.51.100.1"},
		"split.test": {"192.0.2.10", "198.51.100.1"}, "empty.test": {}, "broken.test": nil,
	}
	p := tenancy.DomainPolicy{Targets: []string{"Edge.test", "192.0.2.99"}, Lookup: dns}
	for domain, want := range map[string]error{
		"ok.test": nil, "both.test": nil, "mapped.test": nil, "given.test": nil,
		"other.test": tenancy.ErrNotPointing, "split.test": tenancy.ErrNotPointing, "empty.test": tenancy.ErrNotPointing,
		"missing.test": tenancy.ErrNotPointing, "broken.test": tenancy.ErrLookupFailed,
	} {
		if err := p.Verify(context.Background(), domain); !errors.Is(err, want) || (want == nil && err != nil) {
			t.Errorf("%s: %v, want %v", domain, err, want)
		}
	}

	// A target that cannot be looked up does not turn into "your domain is wrong".
	broken := tenancy.DomainPolicy{Targets: []string{"broken.test"}, Lookup: dns}
	if err := broken.Verify(context.Background(), "ok.test"); !errors.Is(err, tenancy.ErrLookupFailed) {
		t.Errorf("broken target: %v", err)
	}
	// Without targets the platform domain is where shops point.
	fallback := tenancy.DomainPolicy{PlatformDomain: "edge.test", Lookup: dns}
	if err := fallback.Verify(context.Background(), "ok.test"); err != nil {
		t.Errorf("platform domain as target: %v", err)
	}
	if err := (tenancy.DomainPolicy{Lookup: dns}).Verify(context.Background(), "ok.test"); !errors.Is(err, tenancy.ErrNoTarget) {
		t.Errorf("no target: %v", err)
	}
	slow := tenancy.DomainPolicy{Targets: []string{"192.0.2.10"}, Lookup: silent{}, Timeout: 10 * time.Millisecond}
	if err := slow.Verify(context.Background(), "ok.test"); !errors.Is(err, tenancy.ErrLookupFailed) {
		t.Errorf("silent server: %v", err)
	}
}
