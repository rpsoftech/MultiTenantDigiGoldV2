package invoice

import "testing"

func TestStatementLineWithoutMoneyIsBlank(t *testing.T) {
	if got := lineRupees(0); got != "" {
		t.Errorf("a withdrawal line shows %q", got)
	}
	if got := lineRupees(-100_000); got != Rupees(-100_000) {
		t.Errorf("a priced line shows %q", got)
	}
}
