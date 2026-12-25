package vendorbuy

import (
	"net/url"
	"testing"
)

// The same vector is checked against the vendor service's own Sign (services/vendor, sign_vector_test.go). If one side
// changes the signed string, one of the two tests fails.
func TestSignMatchesTheVendorService(t *testing.T) {
	got := sign("vector-secret", 1_800_000_000, "POST", "/v1/orders", url.Values{},
		[]byte(`{"metal":"gold","quantity_mg":1000,"reference":"r"}`))
	if got != "887a1d7b21a858b037fa460713993a7ead362c6d7eb80e587d6d5926ece8f869" {
		t.Fatalf("signature %s", got)
	}
}
