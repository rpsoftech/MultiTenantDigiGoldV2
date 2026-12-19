package wiring

import (
	"errors"
	"fmt"
	"log/slog"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

// newOTPSender picks the code delivery. The log sender prints codes, so it needs an explicit OTP_SENDER=log and is
// refused in production. Until a real provider exists, production cannot enable authentication.
func newOTPSender(cfg config.Config, np notifyParts, log *slog.Logger) (notify.Sender, error) {
	switch cfg.OTPSender {
	case "log":
		if cfg.Env == "production" {
			return nil, errors.New("OTP_SENDER=log is not allowed when APP_ENV=production")
		}
		log.Warn("OTP_SENDER=log: one time codes are written to the log, for local and staging use only")
		return notify.LogSender{Log: log}, nil
	case "provider":
		if np.WhatsApp == nil {
			return nil, errors.New("OTP_SENDER=provider needs NOTIFY_WHATSAPP_PROVIDER")
		}
		ps := notify.ProviderSender{Provider: np.WhatsApp}
		if np.WhatsAppFallback != nil {
			ps.Fallbacks = []notify.Provider{np.WhatsAppFallback}
		}
		ps.Fallbacks = append(ps.Fallbacks, np.WhatsAppMore...)
		return ps, nil
	case "":
		return nil, errors.New("OTP_SENDER is not set: configure a sender (OTP_SENDER=log for local use, or provider)")
	}
	return nil, fmt.Errorf("OTP_SENDER %q is not supported", cfg.OTPSender)
}
