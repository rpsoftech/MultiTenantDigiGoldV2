package wiring

import (
	"io"
	"log/slog"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
)

func TestWireKYCRules(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	deps := server.Deps{Auth: &auth.Service{}}
	// Off by default.
	if err := wireKYC(&deps, config.Config{}, nil, eventParts{}, log); err != nil || deps.KYC != nil {
		t.Fatalf("off: %v", err)
	}
	// Unknown provider, incomplete Setu settings and the fake in production are startup errors.
	for name, cfg := range map[string]config.Config{
		"unknown":   {KYC: config.KYC{Provider: "nope"}},
		"setu bare": {KYC: config.KYC{Provider: "setu"}},
		"fake prod": {Env: "production", KYC: config.KYC{Provider: "fake"}},
	} {
		d := server.Deps{Auth: &auth.Service{}}
		if err := wireKYC(&d, cfg, nil, eventParts{}, log); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}
