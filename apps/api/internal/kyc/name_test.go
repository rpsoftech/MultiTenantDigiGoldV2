package kyc

import "testing"

func TestNameMatches(t *testing.T) {
	cases := []struct {
		customer, holder string
		want             bool
	}{
		{"Rajesh Patil", "Rajesh Patil", true},
		{"rajesh PATIL", "Rajesh Patil", true},
		{"  Rajesh   Patil ", "RAJESH  PATIL", true},
		{"Patil Rajesh", "Rajesh Patil", true},
		{"Rajesh Patil.", "Rajesh, Patil", true},
		{"R. Patil", "Rajesh Patil", true},
		{"Rajesh Patil", "R Patil", true},
		{"R.K. Patil", "Rajesh Kumar Patil", true},
		{"R Rajesh", "Rajesh Ravi", true}, // the initial takes the other word
		{"Rajesh Patil", "Rajesh Kumar Patil", true},
		{"Kumar Patil", "Rajesh Kumar Patil", true},
		{"Anne-Marie D'Souza", "ANNE MARIE DSOUZA", true},
		{"D’Souza Anne", "Anne D'Souza", true},
		{"Rajesh", "Rajesh", true},
		{"रमेश पाटील", "पाटील रमेश", true},

		{"Rajesh Patil", "Suresh Patil", false},
		{"Rajesh Shah", "Rajesh Patil", false},
		{"Rajesh", "Rajesh Patil", false}, // two words must match
		{"Patil", "Rajesh Patil", false},  // two words must match
		{"Rajesh Patil", "Rajesh", false}, // every word of the customer's name must match
		{"Rajesh Kumar Patil", "Rajesh Patil", false},
		{"Patil Patil", "Rajesh Patil", false},     // each word of the holder's name serves once
		{"R R Patil", "Rajesh Kumar Patil", false}, // one R only
		{"S Patil", "Rajesh Patil", false},
		{"Raj Patil", "Rajesh Patil", false}, // a short form is not an initial
		{"RK Patil", "Rajesh Kumar Patil", false},
		{"R P", "Rajesh Patil", false}, // initials alone name nobody
		{"R", "Rajesh", false},
		{"", "Rajesh Patil", false},
		{"Rajesh Patil", "", false},
		{"Rajesh Patil", " .,- ", false},
		{"...", "...", false},
	}
	for _, c := range cases {
		if got := NameMatches(c.customer, c.holder); got != c.want {
			t.Errorf("NameMatches(%q, %q) = %v, want %v", c.customer, c.holder, got, c.want)
		}
	}
}
