package wiring

import (
	"log/slog"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

// passwordResetProviders is how staff reset links leave: the email provider in use. Outside production the log
// provider comes last, so a server with no mail server (staging) still shows the link in the worker log. In
// production nothing writes the link to a log.
func passwordResetProviders(cfg config.Config, np notifyParts, log *slog.Logger) []notify.Provider {
	var out []notify.Provider
	if np.Email != nil {
		out = append(out, np.Email)
	}
	if cfg.Env != "production" {
		return append(out, notify.LogProvider{Log: log, Ch: notify.ChannelEmail})
	}
	if len(out) == 0 {
		log.Warn("no email provider is configured: staff password reset links cannot be sent")
	}
	return out
}
