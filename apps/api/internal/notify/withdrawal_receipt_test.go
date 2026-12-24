package notify

import (
	"strings"
	"testing"
	"time"
)

// A withdrawal is a weight. The receipt says what left the wallet and names no price.
func TestWithdrawalReceiptNamesNoPrice(t *testing.T) {
	p := ReceiptParams(Receipt{Kind: "withdrawal", Metal: "gold", QuantityMg: -4000, BalanceMg: 6000, Reference: "r-1",
		IssuedAt: time.Date(2026, 12, 24, 6, 0, 0, 0, time.UTC)}, "Shop A")
	c, err := Render(KindReceiptWithdrawal, p)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"4.000 g", "gold", "6.000 g", "r-1"} {
		if !strings.Contains(c.Text, want) {
			t.Errorf("no %q in %q", want, c.Text)
		}
	}
	if strings.Contains(c.Text, "Rs ") || strings.Contains(c.Text, "worth") {
		t.Errorf("the receipt names a price: %q", c.Text)
	}
	tpl, _ := TemplateOf(KindReceiptWithdrawal)
	for _, name := range tpl.Params {
		if name == "paid" {
			t.Error("the WhatsApp template still has the paid field")
		}
	}
}
