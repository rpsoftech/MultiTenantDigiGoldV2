package main

import (
	"strings"
	"testing"
)

func TestRunStopsOnBadConfig(t *testing.T) {
	for _, k := range []string{"DATABASE_URL", "VENDOR_SECRET_KEY", "VENDOR_OPERATOR_PASSWORD", "VENDOR_RATES_URL"} {
		t.Setenv(k, "")
	}
	err := run()
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("want a DATABASE_URL error, got %v", err)
	}
	t.Setenv("DATABASE_URL", "postgres://x")
	if err := run(); err == nil || !strings.Contains(err.Error(), "VENDOR_SECRET_KEY") {
		t.Fatalf("want a key error, got %v", err)
	}
}
