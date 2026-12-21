package gateway

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func listItems(from, n int) string {
	var b strings.Builder
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `{"id":"pay_%d","order_id":"order_%d","amount":1000,"currency":"INR","status":"captured","created_at":1700000000}`, from+i, from+i)
	}
	return b.String()
}

func TestListPaymentsPagesAndMapsRefund(t *testing.T) {
	var queries []string
	r := stub(t, func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet || req.URL.Path != "/v1/payments" {
			t.Errorf("unexpected %s %s", req.Method, req.URL.Path)
		}
		queries = append(queries, req.URL.RawQuery)
		switch req.URL.Query().Get("skip") {
		case "0":
			_, _ = w.Write([]byte(`{"entity":"collection","items":[` + listItems(0, 100) + `]}`))
		default:
			_, _ = w.Write([]byte(`{"entity":"collection","items":[` +
				`{"id":"pay_x","order_id":"o","amount":5000,"currency":"inr","status":"refunded","amount_refunded":5000,"created_at":1700000100},` +
				`{"id":"pay_y","order_id":"o2","amount":900,"currency":"INR","status":"failed","created_at":1700000200}]}`))
		}
	})
	from := time.Unix(1700000000, 0).UTC()
	got, err := r.ListPayments(context.Background(), testCreds, from, from.Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 102 {
		t.Fatalf("got %d payments, want 102", len(got))
	}
	if len(queries) != 2 || !strings.Contains(queries[0], "from=1700000000") || !strings.Contains(queries[0], fmt.Sprintf("to=%d", from.Unix()+86400-1)) ||
		!strings.Contains(queries[1], "skip=100") {
		t.Fatalf("queries %v", queries)
	}
	x := got[100]
	if x.ID != "pay_x" || x.State != PaymentPending || x.AmountRefundedPaise != 5000 || x.Currency != "INR" || x.PaidAt.Unix() != 1700000100 {
		t.Fatalf("%+v", x)
	}
	if got[101].State != PaymentFailed || got[0].State != PaymentCaptured {
		t.Fatalf("states %+v %+v", got[0], got[101])
	}
}

func TestListPaymentsErrors(t *testing.T) {
	from := time.Unix(1700000000, 0).UTC()
	for name, tc := range map[string]struct {
		status int
		body   string
		want   error
	}{
		"server error": {500, `{}`, ErrUnavailable},
		"rate limited": {429, `{}`, ErrUnavailable},
		"bad key":      {401, `{"error":{"description":"bad key"}}`, ErrRejected},
		"unreadable":   {200, `not json`, ErrUnavailable},
		"no id":        {200, `{"items":[{"amount":1}]}`, ErrUnavailable},
		"not found":    {404, `{}`, ErrUnavailable},
	} {
		t.Run(name, func(t *testing.T) {
			r := stub(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			})
			_, err := r.ListPayments(context.Background(), testCreds, from, from.Add(time.Hour))
			if !errors.Is(err, tc.want) {
				t.Fatalf("got %v, want %v", err, tc.want)
			}
		})
	}
	if _, err := (&Razorpay{}).ListPayments(context.Background(), testCreds, from, from); !errors.Is(err, ErrRejected) {
		t.Fatalf("empty range: %v", err)
	}
}

func TestListPaymentsNeverReturnsAShortList(t *testing.T) {
	r := stub(t, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"items":[` + listItems(0, 100) + `]}`))
	})
	from := time.Unix(1700000000, 0).UTC()
	got, err := r.ListPayments(context.Background(), testCreds, from, from.Add(time.Hour))
	if !errors.Is(err, ErrUnavailable) || got != nil {
		t.Fatalf("an endless list must fail, got %d items and %v", len(got), err)
	}
}

func TestFakeListPaymentsFiltersByPaidAt(t *testing.T) {
	f := &Fake{}
	day := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	f.SetPayment(Payment{ID: "pay_in", State: PaymentCaptured, AmountPaise: 1, PaidAt: day.Add(time.Hour)})
	f.SetPayment(Payment{ID: "pay_edge", State: PaymentCaptured, AmountPaise: 1, PaidAt: day.Add(24 * time.Hour)})
	f.SetPayment(Payment{ID: "pay_before", State: PaymentCaptured, AmountPaise: 1, PaidAt: day.Add(-time.Second)})
	got, err := f.ListPayments(context.Background(), nil, day, day.Add(24*time.Hour))
	if err != nil || len(got) != 1 || got[0].ID != "pay_in" {
		t.Fatalf("%+v %v", got, err)
	}
	f.SetListErr(ErrUnavailable)
	if _, err := f.ListPayments(context.Background(), nil, day, day.Add(time.Hour)); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if len(f.ListCalls()) != 2 {
		t.Fatal("list calls not recorded")
	}
}
