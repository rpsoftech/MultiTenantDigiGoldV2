package gateway

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// RazorpayName is the provider name of this adapter, as stored in the tenant's credentials.
const RazorpayName = "razorpay"

const razorpayBase = "https://api.razorpay.com"

// Razorpay talks to the Razorpay REST API with the tenant's own key id and secret. It keeps nothing about a tenant.
//
// This adapter has been tested against a stub HTTP server that follows Razorpay's documented request and response
// shapes. It has not been run against the live service.
type Razorpay struct {
	// BaseURL is the API root. Empty means Razorpay's.
	BaseURL string
	// HTTP is the client. Nil means one with a 10 second timeout.
	HTTP *http.Client
}

var _ Gateway = (*Razorpay)(nil)

// Name implements Gateway.
func (*Razorpay) Name() string { return RazorpayName }

func (r *Razorpay) base() string {
	if r.BaseURL != "" {
		return r.BaseURL
	}
	return razorpayBase
}

func (r *Razorpay) client() *http.Client {
	if r.HTTP != nil {
		return r.HTTP
	}
	return &http.Client{Timeout: 10 * time.Second}
}

// SignRazorpay is Razorpay's HMAC-SHA256 in hex. The webhook signature is over the raw body with the webhook secret;
// the checkout proof is over "order_id|payment_id" with the key secret. It is exported so tests can sign payloads.
func SignRazorpay(secret, message string) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(message))
	return hex.EncodeToString(m.Sum(nil))
}

func sameSignature(want, got string) bool {
	return hmac.Equal([]byte(want), []byte(got))
}

// VerifyPayment implements Gateway.
func (*Razorpay) VerifyPayment(c Creds, p PaymentProof) error { return verifyRazorpayProof(c, p) }

func verifyRazorpayProof(c Creds, p PaymentProof) error {
	secret := c["key_secret"]
	if secret == "" || p.OrderID == "" || p.PaymentID == "" || p.Signature == "" {
		return ErrBadSignature
	}
	if !sameSignature(SignRazorpay(secret, p.OrderID+"|"+p.PaymentID), p.Signature) {
		return ErrBadSignature
	}
	return nil
}

// VerifyWebhook implements Gateway.
func (*Razorpay) VerifyWebhook(c Creds, h http.Header, body []byte) (Event, error) {
	return verifyRazorpayWebhook(c, h, body)
}

func verifyRazorpayWebhook(c Creds, h http.Header, body []byte) (Event, error) {
	secret := c["webhook_secret"]
	if secret == "" {
		return Event{}, ErrNoWebhookSecret
	}
	sig := h.Get("X-Razorpay-Signature")
	if sig == "" || !sameSignature(SignRazorpay(secret, string(body)), sig) {
		return Event{}, ErrBadSignature
	}
	ev, err := parseRazorpayEvent(body)
	if err != nil {
		return Event{}, err
	}
	ev.EventID = h.Get("X-Razorpay-Event-Id")
	return ev, nil
}

type rzpPayment struct {
	ID               string `json:"id"`
	OrderID          string `json:"order_id"`
	Amount           int64  `json:"amount"`
	Currency         string `json:"currency"`
	Status           string `json:"status"`
	CreatedAt        int64  `json:"created_at"`
	Captured         bool   `json:"captured"`
	AmountRefunded   int64  `json:"amount_refunded"`
	ErrorDescription string `json:"error_description"`
}

func (p rzpPayment) toPayment() Payment {
	out := Payment{ID: p.ID, OrderID: p.OrderID, AmountPaise: p.Amount, Currency: strings.ToUpper(p.Currency), FailureReason: p.ErrorDescription,
		AmountRefundedPaise: p.AmountRefunded, State: PaymentPending}
	switch p.Status {
	case "captured":
		out.State = PaymentCaptured
	case "failed":
		out.State = PaymentFailed
	}
	if p.CreatedAt > 0 {
		out.PaidAt = time.Unix(p.CreatedAt, 0).UTC()
	}
	return out
}

func parseRazorpayEvent(body []byte) (Event, error) {
	var in struct {
		Event   string `json:"event"`
		Payload struct {
			Payment struct {
				Entity rzpPayment `json:"entity"`
			} `json:"payment"`
			Refund struct {
				Entity struct {
					ID        string `json:"id"`
					PaymentID string `json:"payment_id"`
					Amount    int64  `json:"amount"`
				} `json:"entity"`
			} `json:"refund"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(body, &in); err != nil || in.Event == "" {
		return Event{}, ErrBadPayload
	}
	pay := in.Payload.Payment.Entity.toPayment()
	switch in.Event {
	case "payment.captured":
		pay.State = PaymentCaptured
		return Event{Kind: EventPaymentCaptured, Payment: pay}, nil
	case "payment.failed":
		pay.State = PaymentFailed
		return Event{Kind: EventPaymentFailed, Payment: pay}, nil
	case "refund.processed", "refund.failed":
		r := in.Payload.Refund.Entity
		kind := EventRefundProcessed
		if in.Event == "refund.failed" {
			kind = EventRefundFailed
		}
		return Event{Kind: kind, RefundID: r.ID, Payment: Payment{ID: r.PaymentID, AmountPaise: r.Amount}}, nil
	}
	return Event{Kind: EventIgnored}, nil
}

// do sends one authenticated JSON request and decodes the answer into out.
func (r *Razorpay) do(ctx context.Context, c Creds, method, path string, header map[string]string, in, out any) error {
	id, secret := c["key_id"], c["key_secret"]
	if id == "" || secret == "" {
		return fmt.Errorf("%w: razorpay key is missing", ErrRejected)
	}
	var rd io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.base()+path, rd)
	if err != nil {
		return err
	}
	req.SetBasicAuth(id, secret)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := r.client().Do(req)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrUnavailable, errString(err))
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch {
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
		return fmt.Errorf("%w: status %d", ErrUnavailable, resp.StatusCode)
	case resp.StatusCode >= 400:
		// The body says why (and never holds our secret); keep only a short description.
		var e struct {
			Error struct {
				Description string `json:"description"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		return fmt.Errorf("%w: status %d: %.200s", ErrRejected, resp.StatusCode, e.Error.Description)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%w: unreadable answer", ErrUnavailable)
	}
	return nil
}

// CreateOrder implements Gateway.
func (r *Razorpay) CreateOrder(ctx context.Context, c Creds, req OrderRequest) (Order, error) {
	if req.AmountPaise <= 0 {
		return Order{}, fmt.Errorf("%w: amount", ErrRejected)
	}
	var out struct {
		ID     string `json:"id"`
		Amount int64  `json:"amount"`
	}
	err := r.do(ctx, c, http.MethodPost, "/v1/orders", nil,
		map[string]any{"amount": req.AmountPaise, "currency": "INR", "receipt": req.Receipt}, &out)
	if err != nil {
		return Order{}, err
	}
	if out.ID == "" || out.Amount != req.AmountPaise {
		return Order{}, fmt.Errorf("%w: the order does not match the request", ErrUnavailable)
	}
	return Order{ID: out.ID, AmountPaise: out.Amount, PublicKey: c["key_id"]}, nil
}

// FetchPayment implements Gateway.
func (r *Razorpay) FetchPayment(ctx context.Context, c Creds, paymentID string) (Payment, error) {
	var out rzpPayment
	if err := r.do(ctx, c, http.MethodGet, "/v1/payments/"+url.PathEscape(paymentID), nil, nil, &out); err != nil {
		return Payment{}, err
	}
	if out.ID != paymentID {
		return Payment{}, fmt.Errorf("%w: wrong payment returned", ErrUnavailable)
	}
	return out.toPayment(), nil
}

// Listing limits: Razorpay allows 100 payments a page. A day with more than listPageLimit pages is refused rather than
// cut short, so a report never claims to have seen everything when it did not.
const (
	listPageSize  = 100
	listPageLimit = 200
)

// ListPayments implements Gateway. Razorpay's from and to are whole seconds and both ends count, so the half open
// range [from, to) asks for to-1s.
func (r *Razorpay) ListPayments(ctx context.Context, c Creds, from, to time.Time) ([]Payment, error) {
	if !to.After(from) {
		return nil, fmt.Errorf("%w: empty time range", ErrRejected)
	}
	var all []Payment
	for page := 0; page < listPageLimit; page++ {
		q := url.Values{}
		q.Set("from", fmt.Sprint(from.Unix()))
		q.Set("to", fmt.Sprint(to.Unix()-1))
		q.Set("count", fmt.Sprint(listPageSize))
		q.Set("skip", fmt.Sprint(page*listPageSize))
		var out struct {
			Items []rzpPayment `json:"items"`
		}
		if err := r.do(ctx, c, http.MethodGet, "/v1/payments?"+q.Encode(), nil, nil, &out); err != nil {
			if errors.Is(err, ErrNotFound) {
				return nil, fmt.Errorf("%w: payment list not found", ErrUnavailable)
			}
			return nil, err
		}
		for _, it := range out.Items {
			if it.ID == "" {
				return nil, fmt.Errorf("%w: a listed payment has no id", ErrUnavailable)
			}
			all = append(all, it.toPayment())
		}
		if len(out.Items) < listPageSize {
			return all, nil
		}
	}
	return nil, fmt.Errorf("%w: more than %d payments in one range", ErrUnavailable, listPageSize*listPageLimit)
}

// Refund implements Gateway. The refund key goes in Razorpay's refund idempotency header.
func (r *Razorpay) Refund(ctx context.Context, c Creds, req RefundRequest) (Refund, error) {
	var out struct {
		ID string `json:"id"`
	}
	err := r.do(ctx, c, http.MethodPost, "/v1/payments/"+url.PathEscape(req.PaymentID)+"/refund",
		map[string]string{"X-Refund-Idempotency": req.Key},
		map[string]any{"amount": req.AmountPaise, "receipt": req.Key}, &out)
	if err != nil {
		return Refund{}, err
	}
	if out.ID == "" {
		return Refund{}, fmt.Errorf("%w: no refund id", ErrUnavailable)
	}
	return Refund{ID: out.ID}, nil
}

// errString words a transport error without its wrapper when it has one. It never formats a nil.
func errString(err error) string {
	if inner := errors.Unwrap(err); inner != nil {
		return inner.Error()
	}
	return err.Error()
}
