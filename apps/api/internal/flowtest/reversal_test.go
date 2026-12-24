package flowtest

import "testing"

func TestOwnerReversesAWrongCounterCredit(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	cust := e.Customer(t, e.A, "9876500911")
	txn := w.buy(t, cust, 6_000_000)
	path, reason := "/v1/admin/transactions/"+txn+"/reverse", map[string]any{"reason": "typed 100 g, meant 10 g"}

	counter, ownerB := e.Staff(t, e.A, "c@a.test", "counter_staff"), e.Staff(t, e.B, "o@b.test", "owner")
	if r := e.Call(t, counter, "POST", path, Key("r"), reason); r.Status != 403 {
		t.Errorf("counter staff reversed: %d", r.Status)
	}
	if r := e.Call(t, ownerB, "POST", path, Key("r"), reason); r.Status != 404 {
		t.Errorf("another shop: %d", r.Status)
	}
	if r := e.Call(t, w.owner, "POST", path, Key("r"), nil); r.Status != 400 {
		t.Errorf("no reason: %d", r.Status)
	}
	before, key := e.Count(t, `SELECT count(*) FROM ledger_entries`), Key("r")
	for i := 0; i < 2; i++ {
		if r := e.Call(t, w.owner, "POST", path, key, reason); r.Status != 200 && r.Status != 201 {
			t.Fatalf("reverse, call %d: %d %v", i+1, r.Status, r.Body)
		}
	}
	if r := e.Call(t, w.owner, "POST", path, Key("r2"), reason); r.Status != 409 {
		t.Errorf("reversed twice: %d", r.Status)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != 0 {
		t.Errorf("balance %d, want 0", got)
	}
	if n := e.Count(t, `SELECT count(*) FROM ledger_entries`); n != before+1 {
		t.Errorf("%d new entries, want 1", n-before)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'ledger.reversed'`); n != 1 {
		t.Errorf("%d audit rows, want 1", n)
	}
}

func TestReverseRefusesMetalAlreadyWithdrawn(t *testing.T) {
	w := newInvoiceWorld(t, false)
	e := w.e
	cust, staff := e.Customer(t, e.A, "9876500912"), e.Staff(t, e.A, "c@a.test", "counter_staff")
	txn := w.buy(t, cust, 6_000_000)
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "coin"))
	base := "/v1/withdrawals/" + cr.Str("uuid")
	e.Call(t, staff, "POST", base+"/accept", "", nil)
	if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp")}); r.Status != 200 {
		t.Fatalf("withdraw: %d %v", r.Status, r.Body)
	}
	left := e.BalanceMg(t, cust.UUID, "gold")

	// The debit of the withdrawal itself cannot be given back from here.
	debit := w.lastTxn(t, cust)
	if r := e.Call(t, w.owner, "POST", "/v1/admin/transactions/"+debit+"/reverse", Key("r"), map[string]any{"reason": "mistake"}); r.Status != 422 || r.ErrCode() != "not_reversible" {
		t.Errorf("reversed a withdrawal: %d %v", r.Status, r.Body)
	}

	r := e.Call(t, w.owner, "POST", "/v1/admin/transactions/"+txn+"/reverse", Key("r"), map[string]any{"reason": "mistake"})
	if r.Status != 422 || r.ErrCode() != "insufficient_balance" {
		t.Errorf("%d %v", r.Status, r.Body)
	}
	if got := e.BalanceMg(t, cust.UUID, "gold"); got != left {
		t.Errorf("balance moved from %d to %d", left, got)
	}
}

// A reversed sale can have its invoice cancelled by a credit note. Before, no screen or route could get there.
func TestCreditNoteFollowsAReversal(t *testing.T) {
	w := newInvoiceWorld(t, true)
	e := w.e
	cust := e.Customer(t, e.A, "9876500913")
	txn := w.buy(t, cust, 600_000)
	other := w.buy(t, cust, 600_000)
	inv := w.issue(t, cust, txn)
	note := "/v1/admin/invoices/" + inv.Str("uuid") + "/credit-note"
	if r := e.Call(t, w.owner, "POST", note, "", nil); r.Status < 400 {
		t.Fatalf("credit note before the reversal: %d %v", r.Status, r.Body)
	}
	reason := map[string]any{"reason": "wrong customer"}
	key := Key("r")
	accountant := e.Staff(t, e.A, "acc@a.test", "accountant")
	if r := e.Call(t, accountant, "POST", "/v1/admin/transactions/"+txn+"/reverse", key, reason); r.Status != 403 {
		t.Errorf("accountant reversed: %d", r.Status)
	}
	if r := e.Call(t, w.owner, "POST", "/v1/admin/transactions/"+txn+"/reverse", key, reason); r.Status != 201 {
		t.Fatalf("reverse: %d %v", r.Status, r.Body)
	}
	// One key is one request: it cannot be spent on a second transaction.
	if r := e.Call(t, w.owner, "POST", "/v1/admin/transactions/"+other+"/reverse", key, reason); r.Status != 409 || r.ErrCode() != "idempotency_key_reused" {
		t.Errorf("key used again: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, w.owner, "POST", note, "", nil); r.Status != 201 {
		t.Errorf("credit note: %d %v", r.Status, r.Body)
	}
}
