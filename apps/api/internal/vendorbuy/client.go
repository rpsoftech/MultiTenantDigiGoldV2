package vendorbuy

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
	"strconv"
	"strings"
	"time"
)

// The signed request of the vendor platform (services/vendor/openapi.yaml). The API does not import the vendor
// service, so the signature is written again here; a fixed test vector in both modules keeps the two the same.
const (
	headerKey       = "X-Vendor-Key"
	headerTimestamp = "X-Vendor-Timestamp"
	headerSignature = "X-Vendor-Signature"
	signPrefix      = "VENDOR-HMAC-SHA256"
	ordersPath      = "/v1/orders"
)

func sign(secret string, ts int64, method, escapedPath string, query url.Values, body []byte) string {
	sum := sha256.Sum256(body)
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(strings.Join([]string{signPrefix, strconv.FormatInt(ts, 10), strings.ToUpper(method), escapedPath,
		query.Encode(), hex.EncodeToString(sum[:])}, "\n")))
	return hex.EncodeToString(m.Sum(nil))
}

// errRejected marks an answer that sending the same request again cannot change.
var errRejected = errors.New("vendorbuy: the vendor refused the order")

type orderRequest struct {
	Metal      string `json:"metal"`
	QuantityMg int64  `json:"quantity_mg"`
	Reference  string `json:"reference"`
}

type vendorOrder struct {
	ID          string `json:"order_id"`
	Metal       string `json:"metal"`
	QuantityMg  int64  `json:"quantity_mg"`
	RatePaiseG  int64  `json:"rate_paise_g"`
	AmountPaise int64  `json:"amount_paise"`
}

// noRedirect keeps a signed request on the configured address.
var noRedirect = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

// placeOrder places the order under idemKey. The same key and request return the same vendor order.
func (s *Service) placeOrder(ctx context.Context, keyID, secret, idemKey string, in orderRequest) (vendorOrder, error) {
	var out vendorOrder
	body, err := json.Marshal(in)
	if err != nil {
		return out, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.timeout())
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(s.BaseURL, "/")+ordersPath, bytes.NewReader(body))
	if err != nil {
		return out, fmt.Errorf("vendorbuy: request: %w", err)
	}
	ts := time.Now().Unix() // the vendor checks the real clock
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", idemKey)
	req.Header.Set(headerKey, keyID)
	req.Header.Set(headerTimestamp, strconv.FormatInt(ts, 10))
	req.Header.Set(headerSignature, sign(secret, ts, req.Method, req.URL.EscapedPath(), req.URL.Query(), body))
	client := s.HTTP
	if client == nil {
		client = noRedirect
	}
	res, err := client.Do(req)
	if err != nil {
		return out, fmt.Errorf("%w: %w", errUnreachable, err)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 16<<10))
	if err != nil {
		return out, fmt.Errorf("%w: reading the answer: %w", errUnreachable, err)
	}
	switch res.StatusCode {
	case http.StatusOK, http.StatusCreated:
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
		return out, fmt.Errorf("%w: status %d: %s", errRejected, res.StatusCode, clip(string(raw)))
	// Everything from here on can pass, on its own or once someone fixes the setup.
	case http.StatusUnauthorized, http.StatusForbidden: // the credential or the tenant's state at the vendor
		return out, fmt.Errorf("%w: status %d: %s", errCredentialRefused, res.StatusCode, clip(string(raw)))
	case http.StatusServiceUnavailable:
		return out, fmt.Errorf("%w: status %d: %s", errNoRate, res.StatusCode, clip(string(raw)))
	default:
		// 404 (wrong address), 429 and server errors among them.
		return out, fmt.Errorf("vendorbuy: vendor answered %d: %s", res.StatusCode, clip(string(raw)))
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return out, fmt.Errorf("vendorbuy: bad answer: %w", err)
	}
	if out.ID == "" || out.Metal != in.Metal || out.QuantityMg != in.QuantityMg || out.RatePaiseG <= 0 || out.AmountPaise < 0 {
		return out, fmt.Errorf("vendorbuy: the vendor answer does not match the order (order %q)", out.ID)
	}
	return out, nil
}

func clip(s string) string {
	if len(s) > 200 {
		s = s[:200]
	}
	return strings.ToValidUTF8(s, "")
}
