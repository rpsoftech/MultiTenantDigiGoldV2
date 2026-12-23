package recon

import (
	"sort"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
)

// Input is everything the comparison needs for one tenant and one day. It is plain data, so the rules can be tested
// without a database or a gateway.
type Input struct {
	Provider string
	// Gateway is what the gateway says about each payment id: the day's list plus the payments looked up one by one.
	Gateway map[string]gateway.Payment
	// Ours are our payment rows by gateway payment id.
	Ours map[string]Payment
	// Credits are the ledger credits by gateway payment id.
	Credits map[string]Credit
}

func ptr(v int64) *int64 { return &v }

// isCaptured is true for a payment the gateway took money for, including one it has since given back.
func isCaptured(p gateway.Payment) bool {
	return p.State == gateway.PaymentCaptured || p.AmountRefundedPaise > 0
}

// Compare applies the rules to one input and returns the findings, ordered by payment id and type. It reads nothing
// else and changes nothing.
//
// Per gateway payment id, with gw the gateway's payment, p our payment row and c our ledger credit:
//   - credited = p.Status is credited, or c exists.
//   - not captured at the gateway but credited: credit_without_captured_payment.
//   - captured, no row and no credit: captured_unrecorded. Captured, row failed: missing_credit.
//     A row in a refund state is expected (the money is going back) and is not a finding.
//   - captured and credited: no credit while the row says credited is missing_credit; a refund at the gateway is
//     refunded_but_credited; an amount that differs is amount_mismatch; metal that differs from the purchase is
//     metal_mismatch; a second credit of the same payment or purchase is duplicate_credit.
//   - a credit that was wholly reversed is no credit: missing_credit for whatever money the gateway still holds,
//     nothing when it holds none (never captured, unknown to it, or all given back) or a refund of ours is under way.
//     The ledger is read as it stands, like the gateway: see docs/reconciliation.md.
func Compare(in Input) []Finding {
	ids := map[string]struct{}{}
	for id := range in.Gateway {
		ids[id] = struct{}{}
	}
	for id := range in.Ours {
		ids[id] = struct{}{}
	}
	for id := range in.Credits {
		ids[id] = struct{}{}
	}
	order := make([]string, 0, len(ids))
	for id := range ids {
		order = append(order, id)
	}
	sort.Strings(order)

	var out []Finding
	for _, id := range order {
		gw, hasGW := in.Gateway[id]
		p, hasP := in.Ours[id]
		c, hasC := in.Credits[id]
		captured := hasGW && isCaptured(gw)
		credited := (hasP && p.Status == "credited") || hasC

		base := Finding{Provider: in.Provider, ProviderPaymentID: id}
		if hasP {
			base.PurchaseUUID, base.PaymentUUID, base.Metal = p.PurchaseUUID, p.UUID, p.Metal
		}
		if hasC {
			base.TransactionUUID = c.TransactionUUID
			if base.Metal == "" {
				base.Metal = c.Metal
			}
		}
		add := func(typ, sev string, f func(*Finding)) {
			x := base
			x.Type, x.Severity = typ, sev
			if f != nil {
				f(&x)
			}
			out = append(out, x)
		}
		ourAmount := func() int64 {
			if hasC {
				return c.AmountPaise
			}
			return p.AmountPaise
		}

		if hasC && c.Reversed {
			kept := gw.AmountPaise - gw.AmountRefundedPaise
			refunding := hasP && (p.Status == "refund_due" || p.Status == "refunded" || p.Status == "refund_failed")
			if captured && kept > 0 && !refunding {
				add(MissingCredit, SevHigh, func(x *Finding) {
					x.ExpectedPaise, x.ActualPaise = ptr(kept), ptr(0)
					x.ExpectedMg, x.ActualMg = ptr(c.QuantityMg), ptr(0)
				})
			}
			continue
		}
		if !captured {
			if credited {
				add(CreditWithoutCapture, SevCritical, func(x *Finding) {
					x.ExpectedPaise, x.ActualPaise = ptr(0), ptr(ourAmount())
					if hasC {
						x.ActualMg = ptr(c.QuantityMg)
					}
				})
			}
			continue
		}
		if !credited {
			switch {
			case !hasP:
				add(CapturedUnrecorded, SevHigh, func(x *Finding) { x.ExpectedPaise = ptr(gw.AmountPaise) })
			case p.Status == "failed":
				add(MissingCredit, SevHigh, func(x *Finding) {
					x.ExpectedPaise, x.ActualPaise = ptr(gw.AmountPaise), ptr(0)
					x.ExpectedMg, x.ActualMg = ptr(p.QuantityMg), ptr(0)
				})
			}
			continue
		}

		// Captured and credited.
		if !hasC {
			add(MissingCredit, SevHigh, func(x *Finding) {
				x.ExpectedPaise, x.ActualPaise = ptr(gw.AmountPaise), ptr(0)
				x.ExpectedMg, x.ActualMg = ptr(p.QuantityMg), ptr(0)
			})
		}
		if gw.AmountRefundedPaise > 0 {
			add(RefundedButCredited, SevCritical, func(x *Finding) {
				x.ExpectedPaise, x.ActualPaise = ptr(gw.AmountPaise-gw.AmountRefundedPaise), ptr(ourAmount())
				if hasC {
					x.ActualMg = ptr(c.QuantityMg)
				}
			})
		} else if (hasP && p.AmountPaise != gw.AmountPaise) || (hasC && c.AmountPaise != gw.AmountPaise) {
			add(AmountMismatch, SevHigh, func(x *Finding) {
				x.ExpectedPaise, x.ActualPaise = ptr(gw.AmountPaise), ptr(p.AmountPaise)
				if hasC && (!hasP || p.AmountPaise == gw.AmountPaise) {
					x.ActualPaise = ptr(c.AmountPaise)
				}
			})
		}
		if hasP && hasC && c.QuantityMg != p.QuantityMg {
			add(MetalMismatch, SevHigh, func(x *Finding) { x.ExpectedMg, x.ActualMg = ptr(p.QuantityMg), ptr(c.QuantityMg) })
		}
		if (hasP && p.CreditedInPurchase > 1) || (hasC && c.EntryCount > 1) {
			add(DuplicateCredit, SevCritical, func(x *Finding) {
				if hasC {
					x.ExpectedMg, x.ActualMg = ptr(c.QuantityMg), ptr(c.QuantityMg*int64(max(c.EntryCount, 1)))
				}
				if hasP && p.CreditedInPurchase > 1 {
					x.ExpectedPaise, x.ActualPaise = ptr(p.AmountPaise), ptr(p.AmountPaise*int64(p.CreditedInPurchase))
				}
			})
		}
	}
	return out
}

// Summarise counts what the day itself holds: the payments the gateway listed for it, our payments and the ledger
// credits of the day. Payments looked up one by one from other days are in the comparison but not in these counts.
func Summarise(listed []gateway.Payment, ours []Payment, credits []Credit, findings []Finding) Summary {
	s := Summary{GatewayPayments: len(listed), RecordedPayments: len(ours), LedgerCredits: len(credits), Findings: len(findings)}
	for _, g := range listed {
		if isCaptured(g) {
			s.GatewayCapturedPaise += g.AmountPaise
		}
	}
	for _, c := range credits {
		if c.Reversed {
			s.LedgerCredits--
			continue
		}
		s.LedgerCreditedPaise += c.AmountPaise
		switch c.Metal {
		case "gold":
			s.GoldMg += c.QuantityMg
		case "silver":
			s.SilverMg += c.QuantityMg
		}
	}
	for _, f := range findings {
		if f.Severity == SevCritical {
			s.Critical++
		}
	}
	return s
}
