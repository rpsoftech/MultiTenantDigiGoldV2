package invoice

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Link limits. A link lives 15 minutes unless the caller asks for another time, up to a day.
const (
	DefaultLinkTTL = 15 * time.Minute
	MinLinkTTL     = time.Minute
	MaxLinkTTL     = 24 * time.Hour
)

// Document kinds a link can point at.
const (
	DocInvoice   = "invoice"
	DocStatement = "statement"
)

// Link errors. A caller answers both with the same 404 so a guess learns nothing.
var (
	ErrLinkInvalid = errors.New("invoice: download link is not valid")
	ErrLinkExpired = errors.New("invoice: download link has expired")
)

// LinkTarget is what a signed link points at.
type LinkTarget struct {
	TenantUUID string
	Doc        string // DocInvoice or DocStatement
	UUID       string
	Expires    time.Time
}

// Signer signs and checks download links. The link is stateless: tenant, document and expiry are in the token and
// an HMAC over them proves the server made it. It grants read access to that one document until it expires.
type Signer struct{ Key []byte }

func (s Signer) mac(payload string) []byte {
	m := hmac.New(sha256.New, s.Key)
	m.Write([]byte("document-link-v1|"))
	m.Write([]byte(payload))
	return m.Sum(nil)
}

// Sign returns the token for t.
func (s Signer) Sign(t LinkTarget) string {
	payload := fmt.Sprintf("%s|%s|%s|%d", t.TenantUUID, t.Doc, t.UUID, t.Expires.Unix())
	enc := base64.RawURLEncoding
	return enc.EncodeToString([]byte(payload)) + "." + enc.EncodeToString(s.mac(payload))
}

// Verify checks the signature and the expiry at now.
func (s Signer) Verify(token string, now time.Time) (LinkTarget, error) {
	enc := base64.RawURLEncoding
	body, sig, ok := strings.Cut(token, ".")
	if !ok || len(token) > 512 {
		return LinkTarget{}, ErrLinkInvalid
	}
	raw, err := enc.DecodeString(body)
	if err != nil {
		return LinkTarget{}, ErrLinkInvalid
	}
	got, err := enc.DecodeString(sig)
	if err != nil || subtle.ConstantTimeCompare(got, s.mac(string(raw))) != 1 {
		return LinkTarget{}, ErrLinkInvalid
	}
	parts := strings.Split(string(raw), "|")
	if len(parts) != 4 {
		return LinkTarget{}, ErrLinkInvalid
	}
	exp, err := strconv.ParseInt(parts[3], 10, 64)
	if err != nil || (parts[1] != DocInvoice && parts[1] != DocStatement) {
		return LinkTarget{}, ErrLinkInvalid
	}
	t := LinkTarget{TenantUUID: parts[0], Doc: parts[1], UUID: parts[2], Expires: time.Unix(exp, 0).UTC()}
	if !now.Before(t.Expires) {
		return LinkTarget{}, ErrLinkExpired
	}
	return t, nil
}

// DeriveKey makes the link signing key from the server's AUTH_SECRET, so no extra secret has to be configured. The key
// is bound to this use: a signature made for a link is worthless for anything else that is keyed from AUTH_SECRET.
func DeriveKey(secret []byte) []byte {
	if len(secret) == 0 {
		return nil
	}
	m := hmac.New(sha256.New, secret)
	m.Write([]byte("invoice-document-links-v1"))
	return m.Sum(nil)
}
