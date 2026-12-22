package sip_test

import "testing"

// A SIP debit at a dynamic price is queued for the vendor exactly once, however often the scheduler runs.
func TestDebitQueuesOneVendorOrder(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500077")
	w.create(c, "k", rupees1000, daily("10:00"))
	w.tick()
	w.at(ist(2026, 12, 7, 10, 0).Add(30e9))
	w.tick()
	w.tick()
	if n := w.count(`SELECT count(*) FROM vendor_orders o JOIN transactions t ON t.id = o.transaction_id
		WHERE t.type = 'sip_buy' AND o.quantity_mg = t.quantity_mg AND o.status = 'pending'`); n != 1 {
		t.Fatalf("%d vendor orders for one debit", n)
	}
}

func TestFixedPriceDebitQueuesNoVendorOrder(t *testing.T) {
	w := newWorld(t)
	w.tn = w.d.SeedTenant(t, "Fixed", "fixed.test", "active")
	w.seedPricing(w.tn, "fixed")
	c := w.customer(w.tn, "9876500078")
	w.create(c, "k", rupees1000, daily("10:00"))
	w.tick()
	w.at(ist(2026, 12, 7, 10, 0).Add(30e9))
	w.tick()
	if w.transactions() != 1 || w.count(`SELECT count(*) FROM vendor_orders`) != 0 {
		t.Fatalf("%d debits, %d vendor orders", w.transactions(), w.count(`SELECT count(*) FROM vendor_orders`))
	}
}
