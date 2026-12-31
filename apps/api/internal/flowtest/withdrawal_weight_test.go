package flowtest

import (
	"strings"
	"testing"
)

// A withdrawal moves weight. It needs no rate, so a closed market or a rate service that is down changes nothing.
func TestWithdrawalNeedsNoRate(t *testing.T) {
	for name, stop := range map[string]func(e *Env){
		"market open":       func(*Env) {},
		"market closed":     func(e *Env) { e.Rates.Open = false },
		"rate service down": func(e *Env) { e.Rates.SetAbsent(true) },
	} {
		for _, payout := range []string{"cash", "coin", "ornament_rebate"} {
			t.Run(name+"/"+payout, func(t *testing.T) {
				e, staff, cust := fundedWorld(t, "9876519001")
				cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, payout))
				if cr.Status != 201 {
					t.Fatalf("create: %d %v", cr.Status, cr.Body)
				}
				base := "/v1/withdrawals/" + cr.Str("uuid")
				if r := e.Call(t, staff, "POST", base+"/accept", "", nil); r.Status != 200 {
					t.Fatalf("accept: %d %v", r.Status, r.Body)
				}
				stop(e)
				body := map[string]any{"otp": cr.Str("otp"), "note": "adjusted against order 42"}
				co := e.Call(t, staff, "POST", base+"/complete", "", body)
				if co.Status != 200 || co.Int("balance_mg") != 9000 {
					t.Fatalf("complete: %d %v", co.Status, co.Body)
				}
				for _, f := range []string{"rate_paise_g", "value_paise"} {
					if v, ok := co.Body[f]; ok {
						t.Errorf("%s is %v: a withdrawal has a weight and no price", f, v)
					}
				}
				if !strings.Contains(co.Str("note"), "adjusted against order 42") {
					t.Errorf("note %q", co.Str("note"))
				}
				if n := e.Count(t, `SELECT count(*) FROM ledger_entries l JOIN transactions t ON t.id = l.transaction_id
					WHERE t.uuid = $1::uuid AND t.type = 'withdrawal' AND l.quantity_mg = -1000 AND l.amount_paise = 0
					AND t.amount_paise = 0 AND t.rate_paise_g = 0`, co.Str("transaction_uuid")); n != 1 {
					t.Errorf("%d ledger entries of -1000 mg with no money, want 1", n)
				}
				// A second call debits nothing.
				if again := e.Call(t, staff, "POST", base+"/complete", "", body); again.Status != 200 {
					t.Errorf("replay: %d %v", again.Status, again.Body)
				}
				if got := e.BalanceMg(t, cust.UUID, "gold"); got != 9000 {
					t.Errorf("balance %d", got)
				}
			})
		}
	}
}

// The export lists a withdrawal by weight. Its money columns are empty, not zero.
func TestExportPutsNoPriceOnAWithdrawal(t *testing.T) {
	e, staff, cust := fundedWorld(t, "9876519002")
	cr := e.Call(t, cust, "POST", "/v1/withdrawals", Key("w"), wd("gold", 1000, "coin"))
	base := "/v1/withdrawals/" + cr.Str("uuid")
	e.Call(t, staff, "POST", base+"/accept", "", nil)
	if r := e.Call(t, staff, "POST", base+"/complete", "", map[string]any{"otp": cr.Str("otp")}); r.Status != 200 {
		t.Fatalf("complete: %d %v", r.Status, r.Body)
	}
	owner := e.Staff(t, e.A, "o@a.test", "owner")
	day := e.Clock.Now().In(istZone).Format("2006-01-02")
	seen := 0
	for _, row := range csvExport(t, e, owner, day, day) {
		if row["type"] != "withdrawal" {
			if row["amount_paise"] == "" || row["rate_paise_g"] == "" {
				t.Errorf("a purchase lost its price: %v", row)
			}
			continue
		}
		seen++
		if row["amount_paise"] != "" || row["rate_paise_g"] != "" || row["quantity_mg"] != "-1000" {
			t.Errorf("withdrawal row: %v", row)
		}
	}
	if seen != 1 {
		t.Errorf("%d withdrawal rows", seen)
	}
}
