package config

import "testing"

func TestAuthSecretOptionalButMustBeLong(t *testing.T) {
	cfg, err := LoadFrom(lookup(map[string]string{"DATABASE_URL": "postgres://x"}))
	if err != nil || cfg.AuthSecret != "" {
		t.Fatalf("unset: %+v %v", cfg, err)
	}
	if _, err := LoadFrom(lookup(map[string]string{"DATABASE_URL": "postgres://x", "AUTH_SECRET": "short"})); err == nil {
		t.Fatal("short secret accepted")
	}
	long := "0123456789abcdef0123456789abcdef"
	cfg, err = LoadFrom(lookup(map[string]string{"DATABASE_URL": "postgres://x", "AUTH_SECRET": long}))
	if err != nil || cfg.AuthSecret != long {
		t.Fatalf("long: %+v %v", cfg, err)
	}
}

func TestTrustedProxiesAndSenderSettings(t *testing.T) {
	cfg, err := LoadFrom(lookup(map[string]string{
		"DATABASE_URL": "postgres://x", "TRUSTED_PROXIES": " 10.0.0.0/8, 192.168.1.5 ,", "OTP_SENDER": "LOG", "APP_ENV": "Production",
	}))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.TrustedProxies) != 2 || cfg.TrustedProxies[0] != "10.0.0.0/8" || cfg.TrustedProxies[1] != "192.168.1.5" {
		t.Fatalf("proxies: %v", cfg.TrustedProxies)
	}
	if cfg.OTPSender != "log" || cfg.Env != "production" {
		t.Fatalf("got %+v", cfg)
	}
	if _, err := LoadFrom(lookup(map[string]string{"DATABASE_URL": "postgres://x", "TRUSTED_PROXIES": "not-an-ip"})); err == nil {
		t.Fatal("bad proxy accepted")
	}
	cfg, _ = LoadFrom(lookup(map[string]string{"DATABASE_URL": "postgres://x"}))
	if len(cfg.TrustedProxies) != 0 || cfg.OTPSender != "" {
		t.Fatalf("defaults: %+v", cfg)
	}
}
