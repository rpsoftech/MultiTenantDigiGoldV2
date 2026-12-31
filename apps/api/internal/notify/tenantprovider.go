package notify

import (
	"context"
	"fmt"
	"sync"
)

// TenantConfig is the provider configuration found for the tenant in the context of a send.
type TenantConfig struct {
	// Provider is the registry name the tenant uses on this channel.
	Provider string
	// Fields are the provider settings (for example a token). Never log them.
	Fields map[string]string
	// Key identifies this exact configuration (tenant, kind, version), so a built provider is reused until the
	// credentials change.
	Key string
	// Shared is true when the configuration is not the tenant's own but the platform default one.
	Shared bool
}

// ConfigSource finds the configuration a tenant uses on a channel: its own, or the platform default's. It reads the
// tenant from ctx. found is false when there is none, in which case the provider built from the environment (if any)
// carries the message.
type ConfigSource interface {
	TenantConfig(ctx context.Context, ch Channel) (cfg TenantConfig, found bool, err error)
}

// Builder makes a provider from stored settings.
type Builder func(fields map[string]string) (Provider, error)

// TenantProvider is one provider name that takes its credentials per tenant at send time. A tenant (or the platform
// default tenant) that has a configuration for this provider name is served with it. A configuration for another
// provider makes this one answer ErrProviderUnavailable, so the failover walk reaches the provider that is meant.
// When nobody has a configuration, Base (built from the environment, the platform's own account) sends.
type TenantProvider struct {
	ProviderName string
	Ch           Channel
	Base         Provider // may be nil
	Source       ConfigSource
	Build        Builder

	mu    sync.Mutex
	cache map[string]Provider
}

// maxCachedProviders bounds the providers built per provider name.
const maxCachedProviders = 256

var _ Provider = (*TenantProvider)(nil)

// Name is the provider name, the same as the provider it stands for.
func (p *TenantProvider) Name() string { return p.ProviderName }

// Channel is the channel of the provider.
func (p *TenantProvider) Channel() Channel { return p.Ch }

// Send resolves the credentials of the tenant in ctx and sends through the provider they describe.
func (p *TenantProvider) Send(ctx context.Context, m Message) (string, error) {
	cfg, found, err := p.Source.TenantConfig(ctx, p.Ch)
	if err != nil {
		return "", fmt.Errorf("notify: provider configuration: %w", err)
	}
	if !found {
		if p.Base == nil {
			return "", ErrProviderUnavailable
		}
		return p.Base.Send(ctx, m)
	}
	if cfg.Provider != p.ProviderName {
		return "", ErrProviderUnavailable
	}
	prov, err := p.provider(cfg)
	if err != nil {
		// The settings were validated when stored, so a build failure is a broken configuration, not a transient one.
		return "", Permanent(fmt.Errorf("notify: the %s configuration cannot be used", p.ProviderName))
	}
	if !cfg.Shared {
		m.FromName = "" // the shop's own account keeps the sender name the shop configured
	}
	return prov.Send(ctx, m)
}

func (p *TenantProvider) provider(cfg TenantConfig) (Provider, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if prov, ok := p.cache[cfg.Key]; ok {
		return prov, nil
	}
	prov, err := p.Build(cfg.Fields)
	if err != nil {
		return nil, err
	}
	if p.cache == nil {
		p.cache = map[string]Provider{}
	}
	for k := range p.cache { // at the bound drop one entry, not the whole cache
		if len(p.cache) < maxCachedProviders {
			break
		}
		delete(p.cache, k)
	}
	p.cache[cfg.Key] = prov
	return prov, nil
}
