package wiring

import (
	"errors"
	"fmt"
	"log/slog"
	"sort"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify/smtpmail"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify/whatsappcloud"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify/whatsappgateway"
)

// notifyParts is the provider side of notifications: the registry of every known provider and the ones in use.
type notifyParts struct {
	Registry *notify.Registry
	WhatsApp notify.Provider // nil when WhatsApp is not used
	// WhatsAppFallback is tried when WhatsApp answers notify.ErrProviderUnavailable; nil when there is none.
	WhatsAppFallback notify.Provider
	Email            notify.Provider // nil when email is not used
	// WhatsAppMore are the providers after the fallback that tenants may choose with their own credentials. Empty
	// unless per-tenant credentials are on.
	WhatsAppMore []notify.Provider
	InUse        []notify.Provider
}

// newNotifyParts registers the providers and picks one per channel by the configured name. A provider whose
// settings are incomplete is a startup error, not a silent skip. The log provider prints message text, so it is
// refused in production.
func newNotifyParts(cfg config.Config, log *slog.Logger) (notifyParts, error) {
	return newNotifyPartsWith(cfg, log, nil)
}

// newNotifyPartsWith is newNotifyParts with per-tenant credentials: with a source, every provider of a channel takes
// its settings from the tenant's own configuration, else the platform default tenant's, else the environment (the
// platform's own account, as before). Without a source nothing changes.
func newNotifyPartsWith(cfg config.Config, log *slog.Logger, src notify.ConfigSource) (notifyParts, error) {
	reg := notify.NewRegistry(
		notify.LogProvider{Log: log, Ch: notify.ChannelWhatsApp},
		notify.LogProvider{Log: log, Ch: notify.ChannelEmail},
	)
	n := cfg.Notify
	if n.WhatsAppCloudPhoneNumberID != "" || n.WhatsAppCloudAccessToken != "" || n.WhatsAppCloudAppSecret != "" || n.WhatsAppProvider == whatsappcloud.Name {
		p, err := whatsappcloud.New(whatsappcloud.Config{
			PhoneNumberID: n.WhatsAppCloudPhoneNumberID, AccessToken: n.WhatsAppCloudAccessToken,
			AppSecret: n.WhatsAppCloudAppSecret, APIBase: n.WhatsAppCloudAPIBase})
		if err != nil {
			return notifyParts{}, fmt.Errorf("WHATSAPP_CLOUD_*: %w", err)
		}
		reg.Register(p)
	}
	if n.WhatsAppGatewayBaseURL != "" || n.WhatsAppGatewayToken != "" || n.WhatsAppProvider == whatsappgateway.Name || n.WhatsAppFallbackProvider == whatsappgateway.Name {
		p, err := whatsappgateway.New(whatsappgateway.Config{BaseURL: n.WhatsAppGatewayBaseURL, Token: n.WhatsAppGatewayToken, Log: log})
		if err != nil {
			return notifyParts{}, fmt.Errorf("WHATSAPP_GATEWAY_*: %w", err)
		}
		reg.Register(p)
	}
	if n.SMTPHost != "" || n.SMTPFrom != "" || n.EmailProvider == smtpmail.Name {
		p, err := smtpmail.New(smtpmail.Config{Host: n.SMTPHost, Port: n.SMTPPort, Username: n.SMTPUsername,
			Password: n.SMTPPassword, From: n.SMTPFrom})
		if err != nil {
			return notifyParts{}, fmt.Errorf("SMTP_*: %w", err)
		}
		reg.Register(p)
	}

	parts := notifyParts{Registry: reg}
	var err error
	if parts.WhatsApp, err = pick(cfg, reg, "NOTIFY_WHATSAPP_PROVIDER", n.WhatsAppProvider, notify.ChannelWhatsApp); err != nil {
		return notifyParts{}, err
	}
	if parts.WhatsAppFallback, err = pick(cfg, reg, "NOTIFY_WHATSAPP_FALLBACK_PROVIDER", n.WhatsAppFallbackProvider, notify.ChannelWhatsApp); err != nil {
		return notifyParts{}, err
	}
	if parts.WhatsAppFallback != nil && parts.WhatsApp == nil {
		return notifyParts{}, errors.New("NOTIFY_WHATSAPP_FALLBACK_PROVIDER needs NOTIFY_WHATSAPP_PROVIDER")
	}
	if parts.WhatsAppFallback != nil && parts.WhatsAppFallback.Name() == parts.WhatsApp.Name() {
		return notifyParts{}, errors.New("NOTIFY_WHATSAPP_FALLBACK_PROVIDER must differ from NOTIFY_WHATSAPP_PROVIDER")
	}
	if parts.Email, err = pick(cfg, reg, "NOTIFY_EMAIL_PROVIDER", n.EmailProvider, notify.ChannelEmail); err != nil {
		return notifyParts{}, err
	}
	if src != nil {
		parts.withTenantCredentials(src, log)
	}
	for _, p := range append([]notify.Provider{parts.WhatsApp, parts.WhatsAppFallback}, parts.WhatsAppMore...) {
		if p != nil {
			parts.InUse = append(parts.InUse, p)
		}
	}
	if parts.Email != nil {
		parts.InUse = append(parts.InUse, parts.Email)
	}
	if len(parts.InUse) == 0 {
		log.Warn("no notification provider is configured: receipts and other customer messages are not sent")
	}
	return parts, nil
}

func pick(cfg config.Config, reg *notify.Registry, key, name string, ch notify.Channel) (notify.Provider, error) {
	if name == "" {
		return nil, nil
	}
	if name == "log" {
		name = "log_" + string(ch)
	}
	p, err := reg.For(name, ch)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", key, err)
	}
	if _, isLog := p.(notify.LogProvider); isLog && cfg.Env == "production" {
		return nil, errors.New(key + "=log is not allowed when APP_ENV=production")
	}
	return p, nil
}

// tenantCloudAPIBase is the WhatsApp Cloud API address for tenant accounts. It is empty (the public API) and is never
// a tenant setting: a tenant must not choose where the server sends its requests. Tests point it at a local server.
var tenantCloudAPIBase string

// tenantBuilders make a provider from the settings a tenant stored. The names match the registry and the schemas of
// internal/tenantconfig.
func tenantBuilders(log *slog.Logger) map[notify.Channel]map[string]notify.Builder {
	return map[notify.Channel]map[string]notify.Builder{
		notify.ChannelWhatsApp: {
			whatsappcloud.Name: func(f map[string]string) (notify.Provider, error) {
				return whatsappcloud.New(whatsappcloud.Config{PhoneNumberID: f["phone_number_id"], AccessToken: f["access_token"],
					AppSecret: f["app_secret"], APIBase: tenantCloudAPIBase})
			},
			whatsappgateway.Name: func(f map[string]string) (notify.Provider, error) {
				return whatsappgateway.New(whatsappgateway.Config{BaseURL: f["base_url"], Token: f["token"], Log: log})
			},
		},
		notify.ChannelEmail: {
			smtpmail.Name: func(f map[string]string) (notify.Provider, error) {
				return smtpmail.New(smtpmail.Config{Host: f["host"], Port: f["port"], Username: f["username"],
					Password: f["password"], From: f["from"]})
			},
		},
	}
}

// withTenantCredentials wraps the providers of each channel so they read credentials per tenant, and adds the
// providers no environment setting selected, so a tenant can use any of them. The environment providers keep the
// first places in the chain and the registry keeps the plain instances (delivery callbacks are checked against them).
func (parts *notifyParts) withTenantCredentials(src notify.ConfigSource, log *slog.Logger) {
	builders := tenantBuilders(log)
	wrap := func(ch notify.Channel, base notify.Provider, name string) notify.Provider {
		b := builders[ch][name]
		if b == nil { // the log provider: it takes no credentials and never matches a tenant configuration
			b = func(map[string]string) (notify.Provider, error) { return nil, errors.New("no credentials for " + name) }
		}
		return &notify.TenantProvider{ProviderName: name, Ch: ch, Base: base, Source: src, Build: b}
	}
	chain := func(ch notify.Channel, env ...notify.Provider) []notify.Provider {
		var out []notify.Provider
		seen := map[string]bool{}
		for _, p := range env {
			if p != nil && !seen[p.Name()] {
				seen[p.Name()] = true
				out = append(out, wrap(ch, p, p.Name()))
			}
		}
		names := make([]string, 0, len(builders[ch]))
		for n := range builders[ch] {
			names = append(names, n)
		}
		sort.Strings(names)
		for _, n := range names {
			if !seen[n] {
				out = append(out, wrap(ch, nil, n))
			}
		}
		return out
	}
	wa := chain(notify.ChannelWhatsApp, parts.WhatsApp, parts.WhatsAppFallback)
	parts.WhatsApp, parts.WhatsAppFallback, parts.WhatsAppMore = wa[0], nil, nil
	if len(wa) > 1 {
		parts.WhatsAppFallback = wa[1]
	}
	if len(wa) > 2 {
		parts.WhatsAppMore = wa[2:]
	}
	em := chain(notify.ChannelEmail, parts.Email)
	parts.Email = em[0]
	if len(em) > 1 {
		log.Warn("more than one email provider is wrapped", "count", len(em)) // not reachable until a second one exists
	}
}
