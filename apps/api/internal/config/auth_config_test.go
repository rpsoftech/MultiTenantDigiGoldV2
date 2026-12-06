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
