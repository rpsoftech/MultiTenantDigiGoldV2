package auth

import (
	"context"
	"log/slog"
)

// OTPSender delivers a one time code to a customer. The real WhatsApp provider plugs in here later.
type OTPSender interface {
	SendOTP(ctx context.Context, phone, otp string) error
}

// LogSender writes the code to the log. For local work and staging only, never production.
type LogSender struct{ Log *slog.Logger }

// SendOTP logs the code.
func (s LogSender) SendOTP(ctx context.Context, phone, otp string) error {
	s.Log.InfoContext(ctx, "otp (log sender, not for production)", "phone", maskPhone(phone), "otp", otp)
	return nil
}

func maskPhone(p string) string {
	if len(p) < 4 {
		return "****"
	}
	return "******" + p[len(p)-4:]
}

// NormalizePhone turns an Indian mobile number into its ten digit form. ok is false for anything else.
func NormalizePhone(s string) (string, bool) {
	digits := make([]byte, 0, len(s))
	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c >= '0' && c <= '9':
			digits = append(digits, c)
		case c == ' ' || c == '-' || (c == '+' && i == 0):
		default:
			return "", false
		}
	}
	d := string(digits)
	switch {
	case len(d) == 12 && d[:2] == "91":
		d = d[2:]
	case len(d) == 11 && d[0] == '0':
		d = d[1:]
	}
	if len(d) != 10 || d[0] < '6' {
		return "", false
	}
	return d, true
}
