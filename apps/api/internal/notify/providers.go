package notify

import (
	"context"
	"log/slog"
)

// LogProvider writes messages to the log instead of sending them. For local work and staging only: it prints
// message parameters, which can include one time codes.
type LogProvider struct {
	Log *slog.Logger
	Ch  Channel
}

// Name is "log_whatsapp" or "log_email": one name per channel, so both can be registered.
func (p LogProvider) Name() string { return "log_" + string(p.Ch) }

// Channel is the channel the log provider stands in for.
func (p LogProvider) Channel() Channel { return p.Ch }

// Send logs the message and returns a made up id.
func (p LogProvider) Send(ctx context.Context, m Message) (string, error) {
	p.Log.InfoContext(ctx, "message (log provider, not for production)", "channel", string(p.Ch), "kind", m.Kind,
		"phone", MaskPhone(m.To.Phone), "email", MaskEmail(m.To.Email), "text", m.Text)
	return "log-" + m.ID, nil
}

// ProviderSender sends one time codes through a provider with the OTP templates. Nothing about the code is stored.
// Fallbacks are tried in order when the provider answers notify.ErrProviderUnavailable.
type ProviderSender struct {
	Provider  Provider
	Fallbacks []Provider
}

// SendOTP renders the template of the purpose and sends it.
func (s ProviderSender) SendOTP(ctx context.Context, phone string, p Purpose, otp string) error {
	kind, ok := otpKind(p)
	if !ok {
		return Permanent(ErrUnknownPurpose)
	}
	c, err := Render(kind, map[string]string{"otp": otp})
	if err != nil {
		return Permanent(err)
	}
	_, _, err = SendWithFailover(ctx, append([]Provider{s.Provider}, s.Fallbacks...),
		Message{Kind: kind, To: Recipient{Phone: phone}, Content: c})
	return err
}

func otpKind(p Purpose) (string, bool) {
	switch p {
	case PurposeLogin:
		return KindOTPLogin, true
	case PurposeCounterCredit:
		return KindOTPCounterCredit, true
	case PurposeWithdrawal:
		return KindOTPWithdrawal, true
	case PurposeCounterCustomer:
		return KindOTPCounterCustomer, true
	}
	return "", false
}
