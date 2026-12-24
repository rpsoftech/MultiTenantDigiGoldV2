package ledger_test

import (
	"errors"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

// A withdrawal is a weight: it is posted with no money. Nothing else may be.
func TestOnlyAWithdrawalIsPostedWithoutAPrice(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")
	for _, typ := range []string{ledger.TypeBuyCounter, ledger.TypeSIPBuy, ledger.TypeBuyOnline} {
		p := credit(cust, "free-"+typ, 1000)
		p.Type, p.ValuePaise, p.PaidPaise, p.RatePaiseG = typ, 0, 0, 0
		if _, err := post(t, d, tn, p); !errors.Is(err, ledger.ErrBadPosting) {
			t.Errorf("%s without a price: %v", typ, err)
		}
	}
	if _, err := post(t, d, tn, credit(cust, "fund", 1000)); err != nil {
		t.Fatal(err)
	}
	p := credit(cust, "out", -400)
	p.Type, p.ValuePaise, p.PaidPaise, p.RatePaiseG = ledger.TypeWithdrawal, 0, 0, 0
	first, err := post(t, d, tn, p)
	if err != nil || first.BalanceMg != 600 {
		t.Fatalf("withdrawal without a price: %+v %v", first, err)
	}
	if again, err := post(t, d, tn, p); err != nil || !again.Replayed || again.BalanceMg != 600 {
		t.Fatalf("replay: %+v %v", again, err)
	}
}
