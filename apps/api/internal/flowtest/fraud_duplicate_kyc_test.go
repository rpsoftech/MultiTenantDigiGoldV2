package flowtest

import (
	"context"
	"testing"
)

// Two accounts of one shop verified with the same PAN through the provider raise one flag. The PAN itself is not kept,
// so the masked value and the name together stand for it.
func TestSamePANThroughTheProviderIsFlaggedInsideOneShop(t *testing.T) {
	const sameMask = "ZZZZE1234F" // another PAN that masks like panA
	e := New(t)
	e.seedTerms(t, termsV)
	ownerA := e.Staff(t, e.A, "owner@a.test", "owner")
	kycd := func(s Session, first, last, pan string) {
		t.Helper()
		e.named(t, s, first, last)
		if _, err := e.DB.Admin.Exec(context.Background(),
			`UPDATE customers SET kyc_tier = 'none', kyc_provider = NULL, kyc_verified_at = NULL WHERE uuid = $1::uuid`, s.UUID); err != nil {
			t.Fatal(err)
		}
		if r := e.verify(t, s, pan); r.Str("status") != "verified" {
			t.Fatalf("%d %v", r.Status, r.Body)
		}
	}
	scan := func() int {
		t.Helper()
		res, err := e.Fraud.Scan(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return res.Flags
	}

	a1 := e.Customer(t, e.A, "9876540101")
	kycd(a1, "Asha", "Patel", panA)
	b1 := e.Customer(t, e.B, "9876540101")
	kycd(b1, "Asha", "Patel", panA)
	other := e.Customer(t, e.A, "9876540102")
	kycd(other, "Meena", "Rao", sameMask) // same masked PAN, another person
	if n := scan(); n != 0 {
		t.Fatalf("flags for two shops and for two people: %d", n)
	}

	a2 := e.Customer(t, e.A, "9876540103")
	kycd(a2, "PATEL.", "asha", panA)
	if n := scan(); n != 1 {
		t.Fatalf("flags: %d", n)
	}
	f := flagByReason(t, flags(t, e, ownerA, "?rule=duplicate_account"), "duplicate_kyc")
	if f["customer_uuid"] != a2.UUID || f["inputs"].(map[string]any)["other_customer_uuid"] != a1.UUID {
		t.Fatalf("flag: %v", f)
	}
	if n := e.Count(t, `SELECT count(*) FROM fraud_flags WHERE reason_code = 'duplicate_kyc' AND rule_version = 2`); n != 1 {
		t.Error("the rule version was not raised")
	}
}
