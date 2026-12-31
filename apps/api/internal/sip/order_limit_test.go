package sip_test

import (
	"context"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sip"
)

// A debit that would buy more than one vendor order can carry is refused before the money is collected.
func TestDebitAboveTheVendorOrderLimitIsNotCollected(t *testing.T) {
	w := newWorld(t)
	if _, err := w.d.Admin.Exec(context.Background(),
		`UPDATE pricing_settings SET max_txn_paise_no_kyc = 0, max_txn_paise_full_kyc = 0 WHERE tenant_id = $1`, w.tn.ID); err != nil {
		t.Fatal(err) // 0: the shop set no limit of its own
	}
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", 2*100_000*flowtest.RatePaiseG, daily("10:00")) // about 200 kg
	w.at(ist(2026, 12, 7, 10, 5))
	if r := w.tick(); r.Failed != 1 {
		t.Fatalf("tick: %+v", r)
	}
	if got := w.runs(s.UUID); got[0].Outcome != sip.RunFailed || len(w.fake.Calls()) != 0 || w.transactions() != 0 {
		t.Fatalf("runs %+v, %d charges, %d transactions", got, len(w.fake.Calls()), w.transactions())
	}
}
