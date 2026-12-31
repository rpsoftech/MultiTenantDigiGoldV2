package recon

import (
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
)

func gwCaptured(id string, amount int64) gateway.Payment {
	return gateway.Payment{ID: id, State: gateway.PaymentCaptured, AmountPaise: amount, Currency: "INR", PaidAt: time.Unix(1700000000, 0)}
}

func ourRow(id, status string, amount int64) Payment {
	return Payment{UUID: "pay-" + id, PurchaseUUID: "pur-" + id, Provider: "razorpay", ProviderPaymentID: id, Status: status,
		AmountPaise: amount, Metal: "gold", QuantityMg: 1000, CreditedInPurchase: 1}
}

func credit(id string, amount int64) Credit {
	return Credit{Key: "online_purchase:razorpay:" + id, ProviderPaymentID: id, TransactionUUID: "txn-" + id, Metal: "gold",
		AmountPaise: amount, QuantityMg: 1000, EntryCount: 1}
}

func one(t *testing.T, in Input, want string) Finding {
	t.Helper()
	got := Compare(in)
	if len(got) != 1 || got[0].Type != want {
		t.Fatalf("want one %s, got %+v", want, got)
	}
	return got[0]
}

func TestCompareCleanDayHasNoFindings(t *testing.T) {
	in := Input{Provider: "razorpay",
		Gateway: map[string]gateway.Payment{"p1": gwCaptured("p1", 5000), "p2": {ID: "p2", State: gateway.PaymentFailed, AmountPaise: 5000}},
		Ours:    map[string]Payment{"p1": ourRow("p1", "credited", 5000), "p2": ourRow("p2", "failed", 5000)},
		Credits: map[string]Credit{"p1": credit("p1", 5000)}}
	if got := Compare(in); len(got) != 0 {
		t.Fatalf("clean day: %+v", got)
	}
}

func TestCompareMissingCredit(t *testing.T) {
	// Recorded as credited, no ledger credit.
	f := one(t, Input{Provider: "razorpay", Gateway: map[string]gateway.Payment{"p1": gwCaptured("p1", 5000)},
		Ours: map[string]Payment{"p1": ourRow("p1", "credited", 5000)}}, MissingCredit)
	if f.Severity != SevHigh || *f.ExpectedPaise != 5000 || *f.ActualPaise != 0 || *f.ExpectedMg != 1000 || *f.ActualMg != 0 ||
		f.PurchaseUUID != "pur-p1" || f.PaymentUUID != "pay-p1" || f.TransactionUUID != "" || f.Metal != "gold" {
		t.Fatalf("%+v", f)
	}
	// Recorded as failed although the gateway captured the money.
	one(t, Input{Provider: "razorpay", Gateway: map[string]gateway.Payment{"p1": gwCaptured("p1", 5000)},
		Ours: map[string]Payment{"p1": ourRow("p1", "failed", 5000)}}, MissingCredit)
}

func TestCompareCreditWithoutCapturedPayment(t *testing.T) {
	cases := map[string]Input{
		"gateway does not know it": {Provider: "razorpay", Ours: map[string]Payment{"p1": ourRow("p1", "credited", 5000)},
			Credits: map[string]Credit{"p1": credit("p1", 5000)}},
		"gateway says failed": {Provider: "razorpay", Gateway: map[string]gateway.Payment{"p1": {ID: "p1", State: gateway.PaymentFailed, AmountPaise: 5000}},
			Ours: map[string]Payment{"p1": ourRow("p1", "credited", 5000)}, Credits: map[string]Credit{"p1": credit("p1", 5000)}},
		"gateway says pending": {Provider: "razorpay", Gateway: map[string]gateway.Payment{"p1": {ID: "p1", State: gateway.PaymentPending, AmountPaise: 5000}},
			Credits: map[string]Credit{"p1": credit("p1", 5000)}},
		"credit with no payment row at all": {Provider: "razorpay", Credits: map[string]Credit{"p1": credit("p1", 5000)}},
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			f := one(t, in, CreditWithoutCapture)
			if f.Severity != SevCritical || *f.ExpectedPaise != 0 || *f.ActualPaise != 5000 {
				t.Fatalf("%+v", f)
			}
		})
	}
}

func TestCompareAmountMismatch(t *testing.T) {
	// Our payment row differs.
	f := one(t, Input{Provider: "razorpay", Gateway: map[string]gateway.Payment{"p1": gwCaptured("p1", 5000)},
		Ours: map[string]Payment{"p1": ourRow("p1", "credited", 4000)}, Credits: map[string]Credit{"p1": credit("p1", 5000)}}, AmountMismatch)
	if *f.ExpectedPaise != 5000 || *f.ActualPaise != 4000 {
		t.Fatalf("%+v", f)
	}
	// Only the ledger credit differs.
	f = one(t, Input{Provider: "razorpay", Gateway: map[string]gateway.Payment{"p1": gwCaptured("p1", 5000)},
		Ours: map[string]Payment{"p1": ourRow("p1", "credited", 5000)}, Credits: map[string]Credit{"p1": credit("p1", 6000)}}, AmountMismatch)
	if *f.ExpectedPaise != 5000 || *f.ActualPaise != 6000 {
		t.Fatalf("%+v", f)
	}
}

func TestCompareMetalMismatch(t *testing.T) {
	c := credit("p1", 5000)
	c.QuantityMg = 1200
	f := one(t, Input{Provider: "razorpay", Gateway: map[string]gateway.Payment{"p1": gwCaptured("p1", 5000)},
		Ours: map[string]Payment{"p1": ourRow("p1", "credited", 5000)}, Credits: map[string]Credit{"p1": c}}, MetalMismatch)
	if *f.ExpectedMg != 1000 || *f.ActualMg != 1200 {
		t.Fatalf("%+v", f)
	}
}

func TestCompareDuplicateCredit(t *testing.T) {
	// Two credited payments on one purchase.
	p := ourRow("p1", "credited", 5000)
	p.CreditedInPurchase = 2
	f := one(t, Input{Provider: "razorpay", Gateway: map[string]gateway.Payment{"p1": gwCaptured("p1", 5000)},
		Ours: map[string]Payment{"p1": p}, Credits: map[string]Credit{"p1": credit("p1", 5000)}}, DuplicateCredit)
	if f.Severity != SevCritical || *f.ActualPaise != 10000 {
		t.Fatalf("%+v", f)
	}
	// Two credit entries under one transaction.
	c := credit("p2", 5000)
	c.EntryCount = 2
	f = one(t, Input{Provider: "razorpay", Gateway: map[string]gateway.Payment{"p2": gwCaptured("p2", 5000)},
		Ours: map[string]Payment{"p2": ourRow("p2", "credited", 5000)}, Credits: map[string]Credit{"p2": c}}, DuplicateCredit)
	if *f.ExpectedMg != 1000 || *f.ActualMg != 2000 {
		t.Fatalf("%+v", f)
	}
}

func TestCompareRefundedButCredited(t *testing.T) {
	g := gwCaptured("p1", 5000)
	g.State, g.AmountRefundedPaise = gateway.PaymentPending, 5000 // Razorpay reports a fully refunded payment as refunded
	f := one(t, Input{Provider: "razorpay", Gateway: map[string]gateway.Payment{"p1": g},
		Ours: map[string]Payment{"p1": ourRow("p1", "credited", 5000)}, Credits: map[string]Credit{"p1": credit("p1", 5000)}}, RefundedButCredited)
	if f.Severity != SevCritical || *f.ExpectedPaise != 0 || *f.ActualPaise != 5000 {
		t.Fatalf("%+v", f)
	}
	// A partial refund of a credited payment is the same finding.
	g = gwCaptured("p2", 5000)
	g.AmountRefundedPaise = 1000
	f = one(t, Input{Provider: "razorpay", Gateway: map[string]gateway.Payment{"p2": g},
		Ours: map[string]Payment{"p2": ourRow("p2", "credited", 5000)}, Credits: map[string]Credit{"p2": credit("p2", 5000)}}, RefundedButCredited)
	if *f.ExpectedPaise != 4000 {
		t.Fatalf("%+v", f)
	}
}

func TestCompareCapturedUnrecorded(t *testing.T) {
	f := one(t, Input{Provider: "razorpay", Gateway: map[string]gateway.Payment{"p1": gwCaptured("p1", 5000)}}, CapturedUnrecorded)
	if f.Severity != SevHigh || *f.ExpectedPaise != 5000 || f.ActualPaise != nil || f.PurchaseUUID != "" {
		t.Fatalf("%+v", f)
	}
}

func TestCompareExpectedRefundStatesAreNotFindings(t *testing.T) {
	// The platform decided to refund (amount mismatch, late payment, duplicate): the money is going back, no metal.
	for _, st := range []string{"refund_due", "refunded", "refund_failed"} {
		in := Input{Provider: "razorpay", Gateway: map[string]gateway.Payment{"p1": gwCaptured("p1", 5000)},
			Ours: map[string]Payment{"p1": ourRow("p1", st, 5000)}}
		if got := Compare(in); len(got) != 0 {
			t.Fatalf("%s: %+v", st, got)
		}
	}
	// A refunded payment the gateway shows as refunded and we also refunded.
	g := gwCaptured("p1", 5000)
	g.State, g.AmountRefundedPaise = gateway.PaymentPending, 5000
	if got := Compare(Input{Provider: "razorpay", Gateway: map[string]gateway.Payment{"p1": g}, Ours: map[string]Payment{"p1": ourRow("p1", "refunded", 5000)}}); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestCompareOrderIsStableAndOnePerType(t *testing.T) {
	in := Input{Provider: "razorpay", Gateway: map[string]gateway.Payment{"b": gwCaptured("b", 1), "a": gwCaptured("a", 1), "c": gwCaptured("c", 1)}}
	got := Compare(in)
	if len(got) != 3 || got[0].ProviderPaymentID != "a" || got[1].ProviderPaymentID != "b" || got[2].ProviderPaymentID != "c" {
		t.Fatalf("%+v", got)
	}
}

func TestFindingsHoldNoMoreThanIdsAmountsAndMetal(t *testing.T) {
	// The Finding type is the only thing stored. Guard its shape so a payload or a person's detail cannot be added by accident.
	want := map[string]bool{"Type": true, "Severity": true, "Provider": true, "ProviderPaymentID": true, "PurchaseUUID": true, "PaymentUUID": true,
		"TransactionUUID": true, "Metal": true, "ExpectedPaise": true, "ActualPaise": true, "ExpectedMg": true, "ActualMg": true}
	typ := reflectFields(Finding{})
	for _, name := range typ {
		if !want[name] {
			t.Errorf("Finding has an unexpected field %s: a finding holds public ids, paise, milligrams and metal only", name)
		}
	}
	if len(typ) != len(want) {
		t.Errorf("Finding has %d fields, want %d", len(typ), len(want))
	}
}

func TestSummarise(t *testing.T) {
	listed := []gateway.Payment{gwCaptured("p1", 5000), {ID: "p2", State: gateway.PaymentFailed, AmountPaise: 700}}
	s := Summarise(listed, []Payment{ourRow("p1", "credited", 5000), ourRow("p2", "failed", 700)},
		[]Credit{credit("p1", 5000), {Metal: "silver", AmountPaise: 300, QuantityMg: 40}},
		[]Finding{{Severity: SevCritical}, {Severity: SevHigh}})
	if s.GatewayPayments != 2 || s.RecordedPayments != 2 || s.LedgerCredits != 2 || s.GatewayCapturedPaise != 5000 ||
		s.LedgerCreditedPaise != 5300 || s.GoldMg != 1000 || s.SilverMg != 40 || s.Findings != 2 || s.Critical != 1 {
		t.Fatalf("%+v", s)
	}
}

func TestCompareReversedCredit(t *testing.T) {
	gone := credit("p1", 5000)
	gone.Reversed, gone.EntryCount = true, 0
	refunded := gwCaptured("p1", 5000)
	refunded.State, refunded.AmountRefundedPaise = gateway.PaymentPending, 5000
	partly := gwCaptured("p1", 5000)
	partly.AmountRefundedPaise = 2000
	failed := gateway.Payment{ID: "p1", State: gateway.PaymentFailed, AmountPaise: 5000}
	for _, c := range []struct {
		name string
		gw   gateway.Payment
		row  string
		kept int64 // 0 means no finding
	}{
		{"money kept", gwCaptured("p1", 5000), "credited", 5000},
		{"partly refunded", partly, "credited", 3000},
		{"wholly refunded", refunded, "credited", 0},
		{"never captured", failed, "credited", 0},
		{"refund of ours under way", gwCaptured("p1", 5000), "refund_due", 0},
	} {
		got := Compare(Input{Provider: "razorpay", Gateway: map[string]gateway.Payment{"p1": c.gw},
			Ours: map[string]Payment{"p1": ourRow("p1", c.row, 5000)}, Credits: map[string]Credit{"p1": gone}})
		if c.kept == 0 {
			if len(got) != 0 {
				t.Errorf("%s: %+v", c.name, got)
			}
			continue
		}
		if len(got) != 1 || got[0].Type != MissingCredit || got[0].Severity != SevHigh || *got[0].ExpectedPaise != c.kept ||
			*got[0].ActualPaise != 0 || *got[0].ExpectedMg != 1000 || *got[0].ActualMg != 0 || got[0].TransactionUUID == "" {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
	// A payment the gateway does not know at all: nothing is held and the metal is taken back.
	if got := Compare(Input{Provider: "razorpay", Ours: map[string]Payment{"p1": ourRow("p1", "credited", 5000)},
		Credits: map[string]Credit{"p1": gone}}); len(got) != 0 {
		t.Errorf("unknown to the gateway: %+v", got)
	}
	if s := Summarise(nil, nil, []Credit{gone, credit("p2", 700)}, nil); s.LedgerCredits != 1 || s.LedgerCreditedPaise != 700 {
		t.Errorf("a reversed credit is counted: %+v", s)
	}
}
