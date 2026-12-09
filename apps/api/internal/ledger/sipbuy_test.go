package ledger_test

import (
	"errors"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

func sipBuy(customer int64, key string, mg int64) ledger.Posting {
	p := credit(customer, key, mg)
	p.Type, p.PaymentMode = ledger.TypeSIPBuy, "online"
	return p
}

// A SIP purchase is a credit that was paid online.
func TestSIPBuyIsACredit(t *testing.T) {
	d := testutil.NewDB(t)
	tn := d.SeedTenant(t, "A", "a.test", "active")
	cust := d.SeedCustomer(t, tn.ID, "9876500001")

	first, err := post(t, d, tn, sipBuy(cust, "sip-1", 250))
	if err != nil || first.BalanceMg != 250 || first.Replayed {
		t.Fatalf("first: %+v %v", first, err)
	}
	again, err := post(t, d, tn, sipBuy(cust, "sip-1", 250))
	if err != nil || !again.Replayed || again.TransactionUUID != first.TransactionUUID {
		t.Fatalf("replay: %+v %v", again, err)
	}
	if n := countEntries(t, d); n != 1 {
		t.Fatalf("%d entries after a replay", n)
	}
	// The same key for a different purchase is refused, and a SIP purchase never takes metal away.
	if _, err := post(t, d, tn, sipBuy(cust, "sip-1", 251)); !errors.Is(err, ledger.ErrKeyConflict) {
		t.Fatalf("changed quantity: %v", err)
	}
	if _, err := post(t, d, tn, sipBuy(cust, "sip-2", -250)); !errors.Is(err, ledger.ErrBadPosting) {
		t.Fatalf("negative sip purchase: %v", err)
	}
	p := sipBuy(cust, "sip-3", 250)
	p.Type = ledger.TypeBuyCounter // the same key is not shared between types
	if _, err := post(t, d, tn, p); err != nil {
		t.Fatalf("counter credit: %v", err)
	}
	var n int
	if err := d.Admin.QueryRow(t.Context(), `SELECT count(*) FROM transactions WHERE type = 'sip_buy' AND payment_mode = 'online'`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("sip_buy transactions: %d %v", n, err)
	}
}
