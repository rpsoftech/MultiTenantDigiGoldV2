package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1" //nolint:gosec // RFC 6238 authenticator apps use HMAC-SHA1
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// TOTP as in RFC 6238: HMAC-SHA1, six digits, thirty second steps. These are what every authenticator app speaks.
const (
	totpDigits = 6
	totpPeriod = 30 * time.Second
	// totpSkew is how many steps either side of now still count, for clocks that drift a little.
	totpSkew = 1

	totpSecretBytes = 20
	recoveryCodeN   = 8
)

var b32 = base32.StdEncoding.WithPadding(base32.NoPadding)

// newTOTPSecret returns a fresh random secret.
func newTOTPSecret() ([]byte, error) {
	b := make([]byte, totpSecretBytes)
	if _, err := rand.Read(b); err != nil {
		return nil, fmt.Errorf("auth: totp secret: %w", err)
	}
	return b, nil
}

func totpStep(t time.Time) int64 { return t.Unix() / int64(totpPeriod/time.Second) }

func hotp(secret []byte, counter int64) string {
	var buf [8]byte
	binary.BigEndian.PutUint64(buf[:], uint64(counter))
	m := hmac.New(sha1.New, secret)
	m.Write(buf[:])
	sum := m.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	bin := binary.BigEndian.Uint32(sum[off:off+4]) & 0x7fffffff
	return fmt.Sprintf("%0*d", totpDigits, bin%1_000_000)
}

// TOTPCode returns the code an authenticator app shows for secret at time t. Tests use it with a fake clock.
func TOTPCode(secret []byte, t time.Time) string { return hotp(secret, totpStep(t)) }

// matchTOTP returns the time step the code belongs to, when it is valid at now and newer than lastStep.
// Every candidate step is compared, so the time taken does not say which one matched.
func matchTOTP(secret []byte, now time.Time, code string, lastStep int64) (int64, bool) {
	code = strings.TrimSpace(code)
	if len(code) != totpDigits {
		return 0, false
	}
	var (
		found int64
		ok    bool
	)
	cur := totpStep(now)
	for d := int64(-totpSkew); d <= totpSkew; d++ {
		step := cur + d
		if subtle.ConstantTimeCompare([]byte(hotp(secret, step)), []byte(code)) == 1 && step > lastStep {
			found, ok = step, true
		}
	}
	return found, ok
}

// otpauthURI is what the authenticator app reads from the QR code.
func otpauthURI(issuer, account string, secret []byte) string {
	v := url.Values{}
	v.Set("secret", b32.EncodeToString(secret))
	v.Set("issuer", issuer)
	v.Set("algorithm", "SHA1")
	v.Set("digits", fmt.Sprint(totpDigits))
	v.Set("period", fmt.Sprint(int(totpPeriod/time.Second)))
	return "otpauth://totp/" + url.PathEscape(issuer) + ":" + url.PathEscape(account) + "?" + v.Encode()
}

// newRecoveryCodes returns n codes like "K7QM2-9XWDA" (ten characters of a 32 letter alphabet).
func newRecoveryCodes(n int) ([]string, error) {
	out := make([]string, 0, n)
	for i := 0; i < n; i++ {
		b := make([]byte, 6) // 48 bits, 10 characters used
		if _, err := rand.Read(b); err != nil {
			return nil, fmt.Errorf("auth: recovery code: %w", err)
		}
		s := b32.EncodeToString(b)[:10]
		out = append(out, s[:5]+"-"+s[5:])
	}
	return out, nil
}

// normalizeRecoveryCode makes "k7qm2 9xwda" and "K7QM2-9XWDA" the same code.
func normalizeRecoveryCode(c string) string {
	c = strings.ToUpper(strings.NewReplacer("-", "", " ", "").Replace(strings.TrimSpace(c)))
	return c
}

func recoveryHash(secret []byte, tenantID, staffID int64, code string) string {
	m := hmac.New(sha256.New, secret)
	fmt.Fprintf(m, "recovery|%d|%d|%s", tenantID, staffID, normalizeRecoveryCode(code))
	return fmt.Sprintf("%x", m.Sum(nil))
}
