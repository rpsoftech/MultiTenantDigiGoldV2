package recon

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/vendorbuy"
)

func sale(id string, quote, mg int64) ledger.Sale {
	return ledger.Sale{TransactionUUID: id, QuoteID: quote, Metal: "gold", QuantityMg: mg}
}

func order(id, status string, mg int64) vendorbuy.Order {
	return vendorbuy.Order{TransactionUUID: id, Metal: "gold", QuantityMg: mg, Status: status}
}

func TestCompareOrders(t *testing.T) {
	silver := order("s", "confirmed", 10)
	silver.Metal = "silver"
	type want struct {
		typ, sev         string
		expected, actual int64
	}
	for _, c := range []struct {
		name   string
		sales  []ledger.Sale
		orders []vendorbuy.Order
		want   []want
	}{
		{"nothing", nil, nil, nil},
		{"bought", []ledger.Sale{sale("s", 1, 10)}, []vendorbuy.Order{order("s", "confirmed", 10)}, nil},
		{"missing", []ledger.Sale{sale("s", 1, 10)}, nil, []want{{VendorOrderMissing, SevCritical, 10, 0}}},
		{"failed", []ledger.Sale{sale("s", 1, 10)}, []vendorbuy.Order{order("s", "failed", 10)}, []want{{VendorOrderFailed, SevHigh, 10, 0}}},
		{"pending", []ledger.Sale{sale("s", 1, 10)}, []vendorbuy.Order{order("s", "pending", 10)}, []want{{VendorOrderPending, SevHigh, 10, 0}}},
		{"other quantity", []ledger.Sale{sale("s", 1, 10)}, []vendorbuy.Order{order("s", "confirmed", 9)}, []want{{VendorOrderMismatch, SevHigh, 10, 9}}},
		{"other metal", []ledger.Sale{sale("s", 1, 10)}, []vendorbuy.Order{silver}, []want{{VendorOrderMismatch, SevHigh, 10, 10}}},
		{"other quantity and failed", []ledger.Sale{sale("s", 1, 10)}, []vendorbuy.Order{order("s", "failed", 9)},
			[]want{{VendorOrderFailed, SevHigh, 10, 0}, {VendorOrderMismatch, SevHigh, 10, 9}}},
		{"order without a sale", nil, []vendorbuy.Order{order("s", "confirmed", 10)}, []want{{VendorOrderMismatch, SevHigh, 0, 10}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := CompareOrders(c.sales, c.orders)
			if len(got) != len(c.want) {
				t.Fatalf("%+v", got)
			}
			for i, w := range c.want {
				f := got[i]
				if f.Type != w.typ || f.Severity != w.sev || *f.ExpectedMg != w.expected || *f.ActualMg != w.actual ||
					f.TransactionUUID != "s" || f.ProviderPaymentID != "sale:s" || f.Provider != "vendor_platform" || f.Metal == "" ||
					f.ExpectedPaise != nil || f.ActualPaise != nil {
					t.Fatalf("finding %d: %+v", i, f)
				}
			}
		})
	}
}

func TestCompareOrdersIsStable(t *testing.T) {
	orders := []vendorbuy.Order{order("c", "confirmed", 1), order("a", "confirmed", 1), order("b", "confirmed", 1)}
	for range 20 {
		got := CompareOrders(nil, orders)
		if len(got) != 3 || got[0].TransactionUUID != "a" || got[1].TransactionUUID != "b" || got[2].TransactionUUID != "c" {
			t.Fatalf("%+v", got)
		}
	}
}

type fakeSources struct {
	sales   []ledger.Sale
	dynamic map[int64]bool
	orders  []vendorbuy.Order
	failAt  string
	earlier []ledger.Sale
	theirs  []vendorbuy.Order
}

var errSource = errors.New("source down")

func (f fakeSources) fail(at string) error {
	if f.failAt == at {
		return errSource
	}
	return nil
}
func (f fakeSources) SalesOn(context.Context, time.Time, time.Time) ([]ledger.Sale, error) {
	return f.sales, f.fail("sales")
}
func (f fakeSources) SalesReversedIn(context.Context, time.Time, time.Time) ([]ledger.Sale, error) {
	return f.earlier, f.fail("reversals")
}
func (f fakeSources) OrdersFor(context.Context, []string) ([]vendorbuy.Order, error) {
	return f.theirs, f.fail("orders of reversals")
}
func (f fakeSources) DynamicQuotes(context.Context, []int64) (map[int64]bool, error) {
	return f.dynamic, f.fail("quotes")
}
func (f fakeSources) OrdersOn(context.Context, time.Time, time.Time) ([]vendorbuy.Order, error) {
	return f.orders, f.fail("orders")
}

func TestOrderCheckLooksAtDynamicPriceSalesOnly(t *testing.T) {
	src := fakeSources{sales: []ledger.Sale{sale("dynamic", 1, 10), sale("fixed", 2, 10)}, dynamic: map[int64]bool{1: true}}
	got, err := OrderCheck{Sales: src, Quotes: src, Orders: src}.Check(context.Background(), Day{}, time.Time{}, time.Time{})
	if err != nil || len(got) != 1 || got[0].TransactionUUID != "dynamic" || got[0].Type != VendorOrderMissing {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestOrderCheckNeverReadsAnErrorAsClean(t *testing.T) {
	for _, at := range []string{"sales", "quotes", "orders", "reversals", "orders of reversals"} {
		src := fakeSources{failAt: at, earlier: []ledger.Sale{sale("e", 1, 10)}, dynamic: map[int64]bool{1: true}}
		if _, err := (OrderCheck{Sales: src, Quotes: src, Orders: src}).Check(context.Background(), Day{}, time.Time{}, time.Time{}); !errors.Is(err, errSource) {
			t.Errorf("%s: %v", at, err)
		}
	}
}

// sequence answers each sales read with the next list, and records the size of every quote lookup.
type sequence struct {
	fakeSources
	reads   [][]ledger.Sale
	n       int
	lookups []int
}

func (q *sequence) SalesOn(context.Context, time.Time, time.Time) ([]ledger.Sale, error) {
	if q.n == len(q.reads) {
		return nil, errSource
	}
	q.n++
	return q.reads[q.n-1], nil
}

func (q *sequence) DynamicQuotes(_ context.Context, ids []int64) (map[int64]bool, error) {
	q.lookups = append(q.lookups, len(ids))
	out := map[int64]bool{}
	for _, id := range ids {
		out[id] = true
	}
	return out, nil
}

func TestOrderCheckSkipsASaleMadeBetweenTheReads(t *testing.T) {
	old, late := sale("old", 1, 10), sale("late", 2, 10)
	src := &sequence{reads: [][]ledger.Sale{{old}, {old, late}}}
	src.orders = []vendorbuy.Order{order("old", "confirmed", 10), order("late", "pending", 10), order("orphan", "confirmed", 10)}
	got, err := OrderCheck{Sales: src, Quotes: src, Orders: src}.Check(context.Background(), Day{}, time.Time{}, time.Time{})
	if err != nil || len(got) != 1 || got[0].TransactionUUID != "orphan" || got[0].Type != VendorOrderMismatch {
		t.Fatalf("%+v %v", got, err)
	}

	// The second read failing is an error, never a clean report.
	src = &sequence{reads: [][]ledger.Sale{{old}}}
	src.orders = []vendorbuy.Order{order("late", "pending", 10)}
	if _, err := (OrderCheck{Sales: src, Quotes: src, Orders: src}).Check(context.Background(), Day{}, time.Time{}, time.Time{}); !errors.Is(err, errSource) {
		t.Fatal(err)
	}
}

func TestOrderCheckAsksForEachQuoteOnceInChunks(t *testing.T) {
	var sales []ledger.Sale
	var orders []vendorbuy.Order
	for i := range lookupChunk + 1 {
		id := strconv.Itoa(i)
		sales = append(sales, sale(id, int64(i), 10))
		orders = append(orders, order(id, "confirmed", 10))
	}
	sales = append(sales, sale("again", 0, 10))
	orders = append(orders, order("again", "confirmed", 10))
	src := &sequence{reads: [][]ledger.Sale{sales}}
	src.orders = orders
	got, err := OrderCheck{Sales: src, Quotes: src, Orders: src}.Check(context.Background(), Day{}, time.Time{}, time.Time{})
	if err != nil || len(got) != 0 || !slices.Equal(src.lookups, []int{lookupChunk, 1}) || src.n != 1 {
		t.Fatalf("%+v %v lookups %v reads %d", got, err, src.lookups, src.n)
	}
}

func TestCompareOrdersOfReversedSales(t *testing.T) {
	part, whole := sale("s", 1, 10), sale("s", 1, 10)
	part.ReversedMg, whole.ReversedMg = 4, 10
	type want struct {
		typ              string
		expected, actual int64
	}
	for _, c := range []struct {
		name   string
		sale   ledger.Sale
		orders []vendorbuy.Order
		want   []want
	}{
		{"bought", whole, []vendorbuy.Order{order("s", "confirmed", 10)}, []want{{VendorOrderReversedSale, 0, 10}}},
		{"still to be bought", whole, []vendorbuy.Order{order("s", "pending", 10)}, []want{{VendorOrderReversedSale, 0, 10}}},
		{"refused", whole, []vendorbuy.Order{order("s", "failed", 10)}, nil},
		{"no order", whole, nil, nil},
		{"partly, bought", part, []vendorbuy.Order{order("s", "confirmed", 10)}, []want{{VendorOrderReversedSale, 6, 10}}},
		{"partly, pending", part, []vendorbuy.Order{order("s", "pending", 10)},
			[]want{{VendorOrderPending, 6, 0}, {VendorOrderReversedSale, 6, 10}}},
		{"partly, no order", part, nil, []want{{VendorOrderMissing, 6, 0}}},
	} {
		got := CompareOrders([]ledger.Sale{c.sale}, c.orders)
		if len(got) != len(c.want) {
			t.Errorf("%s: %+v", c.name, got)
			continue
		}
		for i, w := range c.want {
			if got[i].Type != w.typ || *got[i].ExpectedMg != w.expected || *got[i].ActualMg != w.actual {
				t.Errorf("%s: %+v", c.name, got[i])
			}
		}
	}
}

func TestOrderCheckReportsAnEarlierSaleReversedToday(t *testing.T) {
	old, fixed := sale("old", 1, 10), sale("fixed", 2, 10)
	old.ReversedMg, fixed.ReversedMg = 10, 10
	src := fakeSources{earlier: []ledger.Sale{old, fixed}, dynamic: map[int64]bool{1: true},
		theirs: []vendorbuy.Order{order("old", "confirmed", 10)}}
	got, err := OrderCheck{Sales: src, Quotes: src, Orders: src}.Check(context.Background(), Day{}, time.Time{}, time.Time{})
	if err != nil || len(got) != 1 || got[0].TransactionUUID != "old" || got[0].Type != VendorOrderReversedSale || got[0].Severity != SevHigh {
		t.Fatalf("%+v %v", got, err)
	}
}
