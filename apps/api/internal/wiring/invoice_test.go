package wiring

import (
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/invoice"
)

func TestInvoiceLinksAreSignedWithAKeyDerivedFromTheAuthSecret(t *testing.T) {
	cfg := config.Config{AuthSecret: "0123456789abcdef0123456789abcdef"}
	svc := newInvoices(cfg, nil, quietLog)
	if len(svc.Signer.Key) != 32 || string(svc.Signer.Key) == cfg.AuthSecret {
		t.Fatalf("key %x", svc.Signer.Key)
	}
	// Another secret gives another key, so a link of one deployment is worthless on another.
	other := newInvoices(config.Config{AuthSecret: "fedcba9876543210fedcba9876543210"}, nil, quietLog)
	if string(other.Signer.Key) == string(svc.Signer.Key) {
		t.Fatal("two secrets gave one key")
	}
	if string(svc.Signer.Key) != string(invoice.DeriveKey([]byte(cfg.AuthSecret))) {
		t.Fatal("not the derived key")
	}
}
