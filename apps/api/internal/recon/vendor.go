package recon

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/vendorbuy"
)

// vendorProvider is the provider of every vendor finding: the name the shop's vendor credential is stored under.
const vendorProvider = "vendor_platform"

// Sales is the ledger's list of completed sales with a locked quote. *ledger.Reader is one.
type Sales interface {
	SalesOn(ctx context.Context, from, to time.Time) ([]ledger.Sale, error)
}

// Quotes says which quotes were priced dynamically. *pricing.Reader is one.
type Quotes interface {
	DynamicQuotes(ctx context.Context, ids []int64) (map[int64]bool, error)
}

// Orders is the API's own record of the vendor orders. *vendorbuy.Reader is one.
type Orders interface {
	OrdersOn(ctx context.Context, from, to time.Time) ([]vendorbuy.Order, error)
}

// OrderCheck compares the day's dynamic price sales with the vendor orders queued for them. It reads only our own
// database: it never calls the vendor, needs no vendor credential and never touches the vendor platform's tables.
type OrderCheck struct {
	Sales  Sales
	Quotes Quotes
	Orders Orders
}

var _ Vendor = OrderCheck{}

// Check implements Vendor.
func (c OrderCheck) Check(ctx context.Context, _ Day, from, to time.Time) ([]Finding, error) {
	sales, err := c.Sales.SalesOn(ctx, from, to)
	if err != nil {
		return nil, fmt.Errorf("read sales: %w", err)
	}
	dynamic, err := c.dynamicQuotes(ctx, sales)
	if err != nil {
		return nil, fmt.Errorf("read quotes: %w", err)
	}
	// Orders are read after the sales: an order is written in the transaction of its sale, so none can be missed.
	orders, err := c.Orders.OrdersOn(ctx, from, to)
	if err != nil {
		return nil, fmt.Errorf("read vendor orders: %w", err)
	}
	orders, err = c.withoutLaterSales(ctx, from, to, sales, orders)
	if err != nil {
		return nil, fmt.Errorf("read sales again: %w", err)
	}
	bought := sales[:0:0]
	for _, s := range sales {
		if dynamic[s.QuoteID] {
			bought = append(bought, s)
		}
	}
	return CompareOrders(bought, orders), nil
}

// dynamicQuotes asks once for every quote of the sales, lookupChunk at a time.
func (c OrderCheck) dynamicQuotes(ctx context.Context, sales []ledger.Sale) (map[int64]bool, error) {
	ids := make([]int64, 0, len(sales))
	seen := make(map[int64]bool, len(sales))
	for _, s := range sales {
		if !seen[s.QuoteID] {
			seen[s.QuoteID] = true
			ids = append(ids, s.QuoteID)
		}
	}
	out := make(map[int64]bool, len(ids))
	for i := 0; i == 0 || i < len(ids); i += lookupChunk { // a day with no sale still asks, so an error shows
		found, err := c.Quotes.DynamicQuotes(ctx, ids[i:min(i+lookupChunk, len(ids))])
		if err != nil {
			return nil, err
		}
		for id, dynamic := range found {
			out[id] = dynamic
		}
	}
	return out, nil
}

// withoutLaterSales drops the orders of sales that committed between the two reads, which happens when the running day
// is reconciled. Such a sale is not in sales but is in a second read, made after the orders. An order with no sale in
// either read stays, and so does the order of a sale that was there all along.
func (c OrderCheck) withoutLaterSales(ctx context.Context, from, to time.Time, sales []ledger.Sale, orders []vendorbuy.Order) ([]vendorbuy.Order, error) {
	known := make(map[string]bool, len(sales))
	for _, s := range sales {
		known[s.TransactionUUID] = true
	}
	if !slices.ContainsFunc(orders, func(o vendorbuy.Order) bool { return !known[o.TransactionUUID] }) {
		return orders, nil
	}
	again, err := c.Sales.SalesOn(ctx, from, to)
	if err != nil {
		return nil, err
	}
	later := map[string]bool{}
	for _, s := range again {
		if !known[s.TransactionUUID] {
			later[s.TransactionUUID] = true
		}
	}
	return slices.DeleteFunc(orders, func(o vendorbuy.Order) bool { return later[o.TransactionUUID] }), nil
}

// CompareOrders applies the vendor rules to the dynamic price sales of a day and the orders queued for them. It is
// plain data in and out, ordered by sale and type.
//
//   - A sale with no order: vendor_order_missing (nothing will ever buy it).
//   - An order the vendor refused: vendor_order_failed. One still not bought: vendor_order_pending.
//   - An order whose metal or quantity is not the sale's, or an order with no dynamic price sale behind it:
//     vendor_order_mismatch.
//
// Expected milligrams are what was sold at a dynamic price, actual what the vendor was asked for (mismatch) or has
// sold us (missing, failed, pending: nothing).
func CompareOrders(sales []ledger.Sale, orders []vendorbuy.Order) []Finding {
	byID := make(map[string]vendorbuy.Order, len(orders))
	for _, o := range orders {
		byID[o.TransactionUUID] = o
	}
	var out []Finding
	add := func(typ, sev, sale, metal string, expected, actual int64) {
		out = append(out, Finding{Type: typ, Severity: sev, Provider: vendorProvider, ProviderPaymentID: vendorbuy.SaleKey(sale),
			TransactionUUID: sale, Metal: metal, ExpectedMg: ptr(expected), ActualMg: ptr(actual)})
	}
	for _, s := range sales {
		o, ok := byID[s.TransactionUUID]
		delete(byID, s.TransactionUUID)
		if !ok {
			add(VendorOrderMissing, SevCritical, s.TransactionUUID, s.Metal, s.QuantityMg, 0)
			continue
		}
		if o.Metal != s.Metal || o.QuantityMg != s.QuantityMg {
			add(VendorOrderMismatch, SevHigh, s.TransactionUUID, s.Metal, s.QuantityMg, o.QuantityMg)
		}
		switch o.Status {
		case "confirmed":
		case "failed":
			add(VendorOrderFailed, SevHigh, s.TransactionUUID, s.Metal, s.QuantityMg, 0)
		default:
			add(VendorOrderPending, SevHigh, s.TransactionUUID, s.Metal, s.QuantityMg, 0)
		}
	}
	for id, o := range byID {
		add(VendorOrderMismatch, SevHigh, id, o.Metal, 0, o.QuantityMg)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].TransactionUUID != out[j].TransactionUUID {
			return out[i].TransactionUUID < out[j].TransactionUUID
		}
		return out[i].Type < out[j].Type
	})
	return out
}
