package main

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify/smtpmail"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify/whatsappcloud"
)

// notifyParts is the provider side of notifications: the registry of every known provider and the ones in use.
type notifyParts struct {
	Registry *notify.Registry
	WhatsApp notify.Provider // nil when WhatsApp is not used
	Email    notify.Provider // nil when email is not used
	InUse    []notify.Provider
}

// newNotifyParts registers the providers and picks one per channel by the configured name. A provider whose
// settings are incomplete is a startup error, not a silent skip. The log provider prints message text, so it is
// refused in production.
func newNotifyParts(cfg config.Config, log *slog.Logger) (notifyParts, error) {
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
	if parts.Email, err = pick(cfg, reg, "NOTIFY_EMAIL_PROVIDER", n.EmailProvider, notify.ChannelEmail); err != nil {
		return notifyParts{}, err
	}
	for _, p := range []notify.Provider{parts.WhatsApp, parts.Email} {
		if p != nil {
			parts.InUse = append(parts.InUse, p)
		}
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
