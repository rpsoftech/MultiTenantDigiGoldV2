package pricing

import (
	"context"
	"errors"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"testing"
)

// The vendor service is its own module, so it cannot import the limit. This keeps the two the same.
func TestOrderLimitMatchesTheVendorService(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "../../../../services/vendor/internal/vendorapp/service.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var found bool
	ast.Inspect(f, func(n ast.Node) bool {
		v, ok := n.(*ast.ValueSpec)
		if !ok || len(v.Names) != 1 || v.Names[0].Name != "MaxQuantityMg" {
			return true
		}
		lit, ok := v.Values[0].(*ast.BasicLit)
		if !ok {
			t.Fatal("MaxQuantityMg is not a number any more")
		}
		got, exact := constant.Int64Val(constant.MakeFromLiteral(lit.Value, lit.Kind, 0))
		if found = true; !exact || got != MaxOrderQuantityMg {
			t.Errorf("vendor takes %d mg, sales stop at %d mg", got, MaxOrderQuantityMg)
		}
		return true
	})
	if !found {
		t.Fatal("MaxQuantityMg not found in the vendor service")
	}
}

func TestQuoteStopsAtTheLargestOrderOnADynamicPriceOnly(t *testing.T) {
	svc, st, _, _ := newSvc(t)
	for _, m := range []Metal{Gold, Silver} { // gold is dynamic, silver is fixed
		set := st.settings[m]
		set.MaxTxnNoKYCPaise, set.MaxTxnFullKYCPaise = 0, 0
		st.settings[m] = set
	}
	quote := func(m Metal, mg int64) error {
		_, err := svc.CreateQuote(context.Background(), QuoteRequest{CustomerUUID: "cust-full", Metal: m, QuantityMg: mg})
		return err
	}
	if err := quote(Gold, MaxOrderQuantityMg); err != nil {
		t.Errorf("at the limit: %v", err)
	}
	if err := quote(Gold, MaxOrderQuantityMg+1); !errors.Is(err, ErrOverOrderLimit) || !IsClientError(err) {
		t.Errorf("above the limit: %v", err)
	}
	if err := quote(Silver, MaxOrderQuantityMg+1); err != nil {
		t.Errorf("fixed price above the limit: %v", err)
	}
}
