package config

import "testing"

func TestKYCSettingsAreRead(t *testing.T) {
	cfg, err := LoadFrom(lookup(map[string]string{
		"DATABASE_URL": "postgres://x", "KYC_PROVIDER": "SETU", "SETU_BASE_URL": "https://sandbox.example",
		"SETU_CLIENT_ID": "id", "SETU_CLIENT_SECRET": "secret", "SETU_PRODUCT_INSTANCE_ID": "pid",
	}))
	if err != nil {
		t.Fatal(err)
	}
	k := cfg.KYC
	if k.Provider != "setu" || k.SetuBaseURL != "https://sandbox.example" || k.SetuClientID != "id" ||
		k.SetuClientSecret != "secret" || k.SetuProductInstanceID != "pid" {
		t.Fatalf("%+v", k)
	}
	if cfg, _ = LoadFrom(lookup(map[string]string{"DATABASE_URL": "postgres://x"})); cfg.KYC.Provider != "" {
		t.Fatal("KYC must be off by default")
	}
}
