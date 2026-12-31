package vendorapp

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Request signing.
//
// Headers: X-Vendor-Key (public key id), X-Vendor-Timestamp (unix seconds) and X-Vendor-Signature
// (hex HMAC-SHA256). The signature covers this string, joined with newlines:
//
//	VENDOR-HMAC-SHA256
//	<timestamp>
//	<METHOD>
//	<escaped path>
//	<query, keys sorted, as url.Values.Encode>
//	<hex sha256 of the body, empty body included>
//
// A request is accepted only when the timestamp is within the replay window of the server clock, in either
// direction.
const (
	HeaderKey       = "X-Vendor-Key"
	HeaderTimestamp = "X-Vendor-Timestamp"
	HeaderSignature = "X-Vendor-Signature"
	signPrefix      = "VENDOR-HMAC-SHA256"
)

// StringToSign builds the signed string.
func StringToSign(ts int64, method, escapedPath string, query url.Values, body []byte) string {
	sum := sha256.Sum256(body)
	return strings.Join([]string{
		signPrefix, strconv.FormatInt(ts, 10), strings.ToUpper(method), escapedPath, query.Encode(), hex.EncodeToString(sum[:]),
	}, "\n")
}

// Sign returns the hex signature for secret.
func Sign(secret string, ts int64, method, escapedPath string, query url.Values, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(StringToSign(ts, method, escapedPath, query, body)))
	return hex.EncodeToString(m.Sum(nil))
}

// Verify checks a hex signature in constant time.
func Verify(secret string, ts int64, method, escapedPath string, query url.Values, body []byte, sigHex string) bool {
	got, err := hex.DecodeString(sigHex)
	if err != nil {
		return false
	}
	m := hmac.New(sha256.New, []byte(secret))
	m.Write([]byte(StringToSign(ts, method, escapedPath, query, body)))
	return hmac.Equal(got, m.Sum(nil))
}

// SignRequest sets the three headers on req. It is the reference implementation clients follow, and the tests
// use it.
func SignRequest(req *http.Request, keyID, secret string, now time.Time, body []byte) {
	ts := now.Unix()
	req.Header.Set(HeaderKey, keyID)
	req.Header.Set(HeaderTimestamp, strconv.FormatInt(ts, 10))
	req.Header.Set(HeaderSignature, Sign(secret, ts, req.Method, req.URL.EscapedPath(), req.URL.Query(), body))
}
