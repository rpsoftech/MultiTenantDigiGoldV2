package vendorapp

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
)

// SecretBox encrypts API secrets at rest with AES-256-GCM. The server must recompute signatures, so it needs the
// secret back: a one way hash would not do.
type SecretBox struct{ aead cipher.AEAD }

// NewSecretBox builds a box from a base64 encoded 32 byte key.
func NewSecretBox(b64Key string) (*SecretBox, error) {
	key, err := base64.StdEncoding.DecodeString(b64Key)
	if err != nil || len(key) != 32 {
		return nil, errors.New("vendor: secret key must be 32 bytes, base64 encoded")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	return &SecretBox{aead: aead}, nil
}

// Seal encrypts plain. aad binds the ciphertext to its owner (the key id), so a stolen ciphertext cannot be
// moved to another row.
func (b *SecretBox) Seal(plain, aad []byte) ([]byte, error) {
	nonce := make([]byte, b.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("vendor: nonce: %w", err)
	}
	return b.aead.Seal(nonce, nonce, plain, aad), nil
}

// Open reverses Seal.
func (b *SecretBox) Open(sealed, aad []byte) ([]byte, error) {
	n := b.aead.NonceSize()
	if len(sealed) < n+b.aead.Overhead() {
		return nil, errors.New("vendor: sealed secret too short")
	}
	return b.aead.Open(nil, sealed[:n], sealed[n:], aad)
}

// newCredential makes a public key id and a secret. Both are random.
func newCredential() (keyID, secret string, err error) {
	k, s := make([]byte, 12), make([]byte, 32)
	if _, err = rand.Read(k); err != nil {
		return "", "", err
	}
	if _, err = rand.Read(s); err != nil {
		return "", "", err
	}
	return "vk_" + hex.EncodeToString(k), hex.EncodeToString(s), nil
}
