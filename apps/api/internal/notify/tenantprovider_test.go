package notify

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
)

type fakeSource struct {
	cfg   TenantConfig
	found bool
	err   error
	calls atomic.Int32
}

func (f *fakeSource) TenantConfig(context.Context, Channel) (TenantConfig, bool, error) {
	f.calls.Add(1)
	return f.cfg, f.found, f.err
}

type recorder struct {
	name   string
	fields map[string]string
	sent   []Message
}

func (r *recorder) Name() string     { return r.name }
func (r *recorder) Channel() Channel { return ChannelWhatsApp }
func (r *recorder) Send(_ context.Context, m Message) (string, error) {
	r.sent = append(r.sent, m)
	return r.name + "-id", nil
}

func newTP(name string, base Provider, src ConfigSource, built *[]*recorder) *TenantProvider {
	return &TenantProvider{ProviderName: name, Ch: ChannelWhatsApp, Base: base, Source: src,
		Build: func(f map[string]string) (Provider, error) {
			if f["broken"] != "" {
				return nil, errors.New("bad settings " + f["broken"])
			}
			r := &recorder{name: name, fields: f}
			*built = append(*built, r)
			return r, nil
		}}
}

func TestTenantProviderUsesTheTenantsCredentials(t *testing.T) {
	var built []*recorder
	base := &recorder{name: "wa"}
	src := &fakeSource{found: true, cfg: TenantConfig{Provider: "wa", Fields: map[string]string{"token": "tenant-token"}, Key: "1/whatsapp/1"}}
	tp := newTP("wa", base, src, &built)
	id, err := tp.Send(context.Background(), Message{ID: "m1"})
	if err != nil || id != "wa-id" || len(built) != 1 || built[0].fields["token"] != "tenant-token" || len(base.sent) != 0 {
		t.Fatalf("id=%q err=%v built=%d base=%d", id, err, len(built), len(base.sent))
	}
	// Same configuration: the built provider is reused. A new version builds a new one.
	_, _ = tp.Send(context.Background(), Message{ID: "m2"})
	if len(built) != 1 {
		t.Fatalf("built %d providers for one configuration", len(built))
	}
	src.cfg.Key = "1/whatsapp/2"
	src.cfg.Fields = map[string]string{"token": "rotated-token"}
	_, _ = tp.Send(context.Background(), Message{ID: "m3"})
	if len(built) != 2 || built[1].fields["token"] != "rotated-token" {
		t.Fatalf("after rotation built=%d", len(built))
	}
}

func TestTenantProviderFallsBackToTheEnvironmentProvider(t *testing.T) {
	var built []*recorder
	base := &recorder{name: "wa"}
	tp := newTP("wa", base, &fakeSource{}, &built)
	if _, err := tp.Send(context.Background(), Message{ID: "m"}); err != nil || len(base.sent) != 1 || len(built) != 0 {
		t.Fatalf("err=%v base=%d built=%d", err, len(base.sent), len(built))
	}
	// Without an environment provider there is nothing to send with: the next provider of the chain is tried.
	tp = newTP("wa", nil, &fakeSource{}, &built)
	if _, err := tp.Send(context.Background(), Message{}); !errors.Is(err, ErrProviderUnavailable) {
		t.Fatalf("no base: %v", err)
	}
}

func TestTenantProviderStepsAsideForAnotherProvidersConfiguration(t *testing.T) {
	var built []*recorder
	other := &fakeSource{found: true, cfg: TenantConfig{Provider: "gw", Fields: map[string]string{"token": "t"}, Key: "k"}}
	cloud := newTP("cloud", &recorder{name: "cloud"}, other, &built)
	gw := newTP("gw", nil, other, &built)
	p, id, err := SendWithFailover(context.Background(), []Provider{cloud, gw}, Message{ID: "m"})
	if err != nil || p.Name() != "gw" || id != "gw-id" {
		t.Fatalf("used %v id=%q err=%v", p, id, err)
	}
	if len(built) != 1 || built[0].name != "gw" {
		t.Fatalf("built %+v", built)
	}
}

func TestTenantProviderErrors(t *testing.T) {
	var built []*recorder
	// A lookup failure is transient: it must not be mistaken for "no configuration" and sent from the wrong account.
	base := &recorder{name: "wa"}
	tp := newTP("wa", base, &fakeSource{err: errors.New("db down")}, &built)
	if _, err := tp.Send(context.Background(), Message{}); err == nil || errors.Is(err, ErrPermanent) || len(base.sent) != 0 {
		t.Fatalf("lookup failure: %v, base sent %d", err, len(base.sent))
	}
	// Settings that cannot be built are permanent and do not echo the settings.
	tp = newTP("wa", base, &fakeSource{found: true, cfg: TenantConfig{Provider: "wa", Fields: map[string]string{"broken": "TOPSECRET"}, Key: "k"}}, &built)
	_, err := tp.Send(context.Background(), Message{})
	if !errors.Is(err, ErrPermanent) || strings.Contains(err.Error(), "TOPSECRET") {
		t.Fatalf("broken settings: %v", err)
	}
}

func TestTenantProviderCacheEvictsOneEntryAtTheBound(t *testing.T) {
	var built []*recorder
	src := &fakeSource{found: true, cfg: TenantConfig{Provider: "wa", Fields: map[string]string{"t": "x"}}}
	tp := newTP("wa", nil, src, &built)
	for i := 0; i < maxCachedProviders+10; i++ {
		src.cfg.Key = "k" + strconvI(i)
		if _, err := tp.Send(context.Background(), Message{}); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(tp.cache); n != maxCachedProviders {
		t.Fatalf("cache holds %d, want it bounded at %d (not emptied)", n, maxCachedProviders)
	}
}

func strconvI(i int) string {
	const d = "0123456789"
	if i == 0 {
		return "0"
	}
	s := ""
	for ; i > 0; i /= 10 {
		s = string(d[i%10]) + s
	}
	return s
}

// The sender name of the shop is used on an account that is not the shop's own.
func TestTenantProviderKeepsTheSenderNameOnSharedAccountsOnly(t *testing.T) {
	for _, shared := range []bool{false, true} {
		var built []*recorder
		tp := newTP("wa", nil, &fakeSource{found: true, cfg: TenantConfig{Provider: "wa", Key: "k", Shared: shared}}, &built)
		if _, err := tp.Send(context.Background(), Message{ID: "m", FromName: "Shop A"}); err != nil {
			t.Fatal(err)
		}
		want := ""
		if shared {
			want = "Shop A"
		}
		if got := built[0].sent[0].FromName; got != want {
			t.Errorf("shared=%v: from name %q, want %q", shared, got, want)
		}
	}
	base := &recorder{name: "wa"} // the platform's account from the environment is shared too
	var built []*recorder
	if _, err := newTP("wa", base, &fakeSource{}, &built).Send(context.Background(), Message{FromName: "Shop A"}); err != nil || base.sent[0].FromName != "Shop A" {
		t.Fatalf("environment account: %+v %v", base.sent, err)
	}
}
