package kyc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// SetuName is the registry name of the Setu verifier.
const SetuName = "setu"

// SetuConfig holds the credentials of one Setu product instance. BaseURL is the sandbox or production host.
type SetuConfig struct {
	BaseURL           string
	ClientID          string
	ClientSecret      string
	ProductInstanceID string
	// HTTP is the client used for calls. Nil means a client with a 15 second timeout.
	HTTP *http.Client
}

// Setu verifies a PAN with Setu's PAN verification API.
type Setu struct {
	cfg  SetuConfig
	http *http.Client
}

// NewSetu checks the configuration and returns the verifier.
func NewSetu(cfg SetuConfig) (*Setu, error) {
	cfg.BaseURL = strings.TrimRight(cfg.BaseURL, "/")
	if cfg.BaseURL == "" || cfg.ClientID == "" || cfg.ClientSecret == "" || cfg.ProductInstanceID == "" {
		return nil, errors.New("kyc: setu needs a base URL, client id, client secret and product instance id")
	}
	c := cfg.HTTP
	if c == nil {
		c = &http.Client{Timeout: 15 * time.Second}
	}
	return &Setu{cfg: cfg, http: c}, nil
}

// Name implements Verifier.
func (s *Setu) Name() string { return SetuName }

// setuReply is the documented 200 answer (https://docs.setu.co/api/data/pan). verification is "success" or "failed";
// data.full_name is the name of the PAN holder. Nothing else of data is read.
type setuReply struct {
	Data struct {
		FullName string `json:"full_name"`
	} `json:"data"`
	Verification string `json:"verification"`
	TraceID      string `json:"traceId"`
}

// VerifyPAN implements Verifier. A 200 answer with verification "success" verifies and carries the holder's name; a
// 200 with "failed" or a 422 rejects; every other answer (another verdict, credentials, quota, wrong URL or request,
// server trouble) is an error, because it says nothing about the customer. Neither the PAN, the holder's name nor the
// response body ever goes into an error.
func (s *Setu) VerifyPAN(ctx context.Context, req VerifyRequest) (Result, error) {
	body, err := json.Marshal(map[string]string{"pan": req.PAN, "consent": "Y", "reason": "KYC for digital gold purchase limits"})
	if err != nil {
		return Result{}, errors.New("kyc: setu request")
	}
	hr, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.BaseURL+"/api/verify/pan", bytes.NewReader(body))
	if err != nil {
		return Result{}, errors.New("kyc: setu request")
	}
	hr.Header.Set("Content-Type", "application/json")
	hr.Header.Set("x-client-id", s.cfg.ClientID)
	hr.Header.Set("x-client-secret", s.cfg.ClientSecret)
	hr.Header.Set("x-product-instance-id", s.cfg.ProductInstanceID)
	resp, err := s.http.Do(hr)
	if err != nil {
		// The transport error can quote the URL, which holds no secret, but keep it generic anyway.
		return Result{}, errors.New("kyc: setu is unreachable")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Result{}, errors.New("kyc: setu answer cannot be read")
	}
	switch {
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden,
		resp.StatusCode == http.StatusTooManyRequests, resp.StatusCode >= 500:
		return Result{}, fmt.Errorf("kyc: setu answered %d", resp.StatusCode)
	case resp.StatusCode == http.StatusUnprocessableEntity:
		// Setu answers 422 for a PAN that does not exist or does not validate. Every other 4xx (400, 404, 405, 415, ...)
		// means our request or our configuration is wrong, which says nothing about the customer.
		return Result{Verdict: Rejected, FailureCode: "invalid_pan"}, nil
	case resp.StatusCode != http.StatusOK:
		return Result{}, fmt.Errorf("kyc: setu answered %d", resp.StatusCode)
	}
	var out setuReply
	if err := json.Unmarshal(raw, &out); err != nil {
		return Result{}, errors.New("kyc: setu answer is not understood")
	}
	switch {
	case strings.EqualFold(out.Verification, "failed"):
		return Result{Verdict: Rejected, ProviderRef: out.TraceID, FailureCode: "invalid_pan"}, nil
	case !strings.EqualFold(out.Verification, "success"):
		return Result{}, errors.New("kyc: setu answer is not understood")
	case out.TraceID == "":
		return Result{}, errors.New("kyc: setu answer has no trace id")
	}
	return Result{Verdict: Verified, ProviderRef: out.TraceID, HolderName: out.Data.FullName}, nil
}
