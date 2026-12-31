package vendorapp

import (
	"net/url"
	"testing"
)

// The platform API signs its orders with its own copy of this rule and checks the same vector
// (apps/api/internal/vendorbuy/client_test.go).
func TestSignVectorSharedWithThePlatformAPI(t *testing.T) {
	got := Sign("vector-secret", 1_800_000_000, "POST", "/v1/orders", url.Values{},
		[]byte(`{"metal":"gold","quantity_mg":1000,"reference":"r"}`))
	if got != "887a1d7b21a858b037fa460713993a7ead362c6d7eb80e587d6d5926ece8f869" {
		t.Fatalf("signature %s", got)
	}
}
