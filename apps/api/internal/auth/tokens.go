package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"math/big"

	"github.com/google/uuid"
)

const (
	accessPrefix  = "dga_"
	refreshPrefix = "dgr_"
)

// newToken returns a random opaque token and its sha256 hash. Only the hash is stored.
func newToken(prefix string) (token, hash string, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", "", fmt.Errorf("auth: token: %w", err)
	}
	token = prefix + base64.RawURLEncoding.EncodeToString(b)
	return token, hashToken(token), nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// newOTP returns a uniformly random six digit code.
func newOTP() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", fmt.Errorf("auth: otp: %w", err)
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// otpHash binds the code to the tenant and phone with a server secret, so a stolen row is useless on its own.
func otpHash(secret []byte, tenantID int64, phone, otp string) string {
	m := hmac.New(sha256.New, secret)
	fmt.Fprintf(m, "otp|%d|%s|%s", tenantID, phone, otp)
	return hex.EncodeToString(m.Sum(nil))
}

func equalHash(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

func validUUID(s string) bool {
	_, err := uuid.Parse(s)
	return err == nil
}
