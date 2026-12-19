// Package apikeys issues and checks API keys for a tenant's own systems.
//
// A key looks like dgk_<prefix>_<secret>: eight public characters that name it in lists and logs, and 256 random bits
// that nobody but the holder knows. Only the SHA-256 hash of the whole key is stored, so a copy of the database
// cannot be used to call the API. The key is shown once, when it is made, and is never returned again.
package apikeys

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
)

const (
	keyTag       = "dgk_"
	prefixLen    = 8
	secretBytes  = 32
	prefixLetter = "abcdefghijklmnopqrstuvwxyz0123456789"
)

// Key is a generated key. Plain is the only copy of the secret: Printing it shows nothing.
type Key struct {
	Plain  Secret
	Prefix string
	Hash   []byte
}

// Secret is a full key as the holder sees it. Every way of printing or logging it shows "[redacted]".
type Secret string

const redacted = "[redacted]"

// String implements fmt.Stringer.
func (Secret) String() string { return redacted }

// GoString implements fmt.GoStringer.
func (Secret) GoString() string { return redacted }

// LogValue implements slog.LogValuer.
func (Secret) LogValue() slog.Value { return slog.StringValue(redacted) }

// MarshalJSON writes the redaction marker. The one place that sends the key out uses Reveal.
func (Secret) MarshalJSON() ([]byte, error) { return []byte(`"` + redacted + `"`), nil }

// Reveal returns the key itself. Call it only to hand the key to its holder, once.
func (s Secret) Reveal() string { return string(s) }

// Generate makes a new key from the system random source.
func Generate() (Key, error) {
	pb := make([]byte, prefixLen)
	if _, err := rand.Read(pb); err != nil {
		return Key{}, fmt.Errorf("apikeys: random: %w", err)
	}
	for i, b := range pb {
		pb[i] = prefixLetter[int(b)%len(prefixLetter)]
	}
	sb := make([]byte, secretBytes)
	if _, err := rand.Read(sb); err != nil {
		return Key{}, fmt.Errorf("apikeys: random: %w", err)
	}
	prefix := string(pb)
	plain := keyTag + prefix + "_" + hex.EncodeToString(sb)
	return Key{Plain: Secret(plain), Prefix: prefix, Hash: Hash(plain)}, nil
}

// Hash is what is stored for a key.
func Hash(plain string) []byte {
	h := sha256.Sum256([]byte(plain))
	return h[:]
}

// ErrMalformed means the text is not shaped like a key.
var ErrMalformed = errors.New("apikeys: malformed key")

// Parse splits a presented key into its public prefix. It checks the shape only.
func Parse(plain string) (prefix string, err error) {
	rest, ok := strings.CutPrefix(plain, keyTag)
	if !ok || len(rest) != prefixLen+1+2*secretBytes || rest[prefixLen] != '_' {
		return "", ErrMalformed
	}
	prefix = rest[:prefixLen]
	for i := 0; i < len(prefix); i++ {
		if !strings.ContainsRune(prefixLetter, rune(prefix[i])) {
			return "", ErrMalformed
		}
	}
	if _, err := hex.DecodeString(rest[prefixLen+1:]); err != nil {
		return "", ErrMalformed
	}
	return prefix, nil
}

// Matches compares a presented key with a stored hash in constant time.
func Matches(plain string, stored []byte) bool {
	return subtle.ConstantTimeCompare(Hash(plain), stored) == 1
}
