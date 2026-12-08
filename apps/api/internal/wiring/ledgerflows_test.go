package wiring

import (
	"io"
	"log/slog"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
)

func TestWireLedgerFlowsNeedsAuthAndPrices(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{AuthSecret: "0123456789abcdef0123456789abcdef", OTPSender: "log", Env: "development"}

	// No auth service: nothing is wired and nothing fails.
	d := server.Deps{}
	if err := wireLedgerFlows(&d, cfg, nil, &pricing.Service{}, eventParts{}, log); err != nil || d.Counter != nil || d.Withdrawal != nil {
		t.Fatalf("without auth: %v %v %v", err, d.Counter, d.Withdrawal)
	}
	// Auth but no prices (no Redis): left out as well.
	d = server.Deps{Auth: &auth.Service{}}
	if err := wireLedgerFlows(&d, cfg, nil, nil, eventParts{}, log); err != nil || d.Counter != nil || d.Withdrawal != nil {
		t.Fatalf("without prices: %v %v %v", err, d.Counter, d.Withdrawal)
	}
}

func TestWireLedgerFlowsRefusesUnsafeSenders(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := server.Deps{Auth: &auth.Service{}}
	prices := &pricing.Service{}

	prod := config.Config{AuthSecret: "0123456789abcdef0123456789abcdef", OTPSender: "log", Env: "production"}
	if err := wireLedgerFlows(&d, prod, nil, prices, eventParts{}, log); err == nil {
		t.Error("log sender allowed in production")
	}
	other := config.Config{AuthSecret: "0123456789abcdef0123456789abcdef", OTPSender: "whatsapp", Env: "development"}
	if err := wireLedgerFlows(&d, other, nil, prices, eventParts{}, log); err == nil {
		t.Error("unknown sender accepted")
	}
	if d.Counter != nil || d.Withdrawal != nil {
		t.Error("services wired despite the error")
	}
}
