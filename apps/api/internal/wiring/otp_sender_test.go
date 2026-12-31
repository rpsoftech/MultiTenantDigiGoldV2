package wiring

import (
	"io"
	"log/slog"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

func TestNewOTPSender(t *testing.T) {
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	cases := []struct {
		name   string
		cfg    config.Config
		wantOK bool
	}{
		{"log in dev", config.Config{OTPSender: "log"}, true},
		{"log in staging", config.Config{OTPSender: "log", Env: "staging"}, true},
		{"log in production is refused", config.Config{OTPSender: "log", Env: "production"}, false},
		{"nothing configured is refused", config.Config{}, false},
		{"unknown sender is refused", config.Config{OTPSender: "carrier-pigeon"}, false},
	}
	for _, c := range cases {
		s, err := newOTPSender(c.cfg, notifyParts{}, quiet)
		if (err == nil) != c.wantOK {
			t.Errorf("%s: err = %v", c.name, err)
			continue
		}
		if c.wantOK {
			if _, ok := s.(notify.LogSender); !ok {
				t.Errorf("%s: got %T", c.name, s)
			}
		}
	}
}
