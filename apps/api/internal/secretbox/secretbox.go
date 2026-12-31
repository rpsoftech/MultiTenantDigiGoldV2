// Package secretbox encrypts small secrets at rest with envelope encryption. Every secret gets its own random data
// key (AES-256-GCM); the data key is wrapped by a master key that lives outside the database (environment variable),
// named by a key id. Rotating the master key means adding a new key, making it active and re-wrapping the stored data
// keys: the secrets themselves are not touched.
//
// It is shared infrastructure: any module that stores a secret (provider credentials, webhook signing secrets) uses
// it and keeps the Sealed fields in its own table. The additional data binds a sealed value to its owner (tenant,
// kind), so a value copied to another row does not open.
package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"sort"
	"strings"
)

// KeySize is the size of a master key in bytes.
const KeySize = 32

var (
	// ErrUnknownKey means a sealed value names a master key this process does not hold.
	ErrUnknownKey = errors.New("secretbox: unknown key id")
	// ErrOpen means the value did not open: wrong key, wrong additional data or damaged bytes. The cause is not
	// told apart on purpose.
	ErrOpen = errors.New("secretbox: cannot open sealed value")
	// ErrNoKeys is returned by an empty keyring.
	ErrNoKeys = errors.New("secretbox: no master key configured")
)

// Sealed is an encrypted secret as stored. None of the fields is secret on its own.
type Sealed struct {
	KeyID      string // master key that wrapped the data key
	WrappedDEK []byte // data key encrypted by the master key (nonce first)
	Ciphertext []byte // the secret encrypted by the data key (nonce first)
}

// Keyring holds the master keys by id and says which one seals new values.
type Keyring struct {
	keys   map[string][]byte
	active string
}

// NewKeyring returns a keyring. active must be one of keys, and every key must be KeySize bytes.
func NewKeyring(keys map[string][]byte, active string) (*Keyring, error) {
	if len(keys) == 0 {
		return nil, ErrNoKeys
	}
	k := &Keyring{keys: make(map[string][]byte, len(keys)), active: active}
	for id, key := range keys {
		if id == "" || strings.ContainsAny(id, ", :") {
			return nil, fmt.Errorf("secretbox: bad key id %q", id)
		}
		if len(key) != KeySize {
			return nil, fmt.Errorf("secretbox: key %q must be %d bytes", id, KeySize)
		}
		k.keys[id] = append([]byte(nil), key...)
	}
	if _, ok := k.keys[active]; !ok {
		return nil, fmt.Errorf("secretbox: active key %q is not in the keyring", active)
	}
	return k, nil
}

// ParseKeys reads "id:base64key,id2:base64key2" (standard or URL base64 of 32 bytes) and returns a keyring whose
// active key is active. Errors never include key material.
func ParseKeys(spec, active string) (*Keyring, error) {
	keys := map[string][]byte{}
	for _, part := range strings.Split(spec, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		id, enc, ok := strings.Cut(part, ":")
		if !ok {
			return nil, errors.New("secretbox: each key must be id:base64")
		}
		raw, err := base64.StdEncoding.DecodeString(enc)
		if err != nil {
			if raw, err = base64.URLEncoding.DecodeString(enc); err != nil {
				return nil, fmt.Errorf("secretbox: key %q is not base64", id)
			}
		}
		if _, dup := keys[id]; dup {
			return nil, fmt.Errorf("secretbox: key id %q is listed twice", id)
		}
		keys[id] = raw
	}
	if active == "" && len(keys) == 1 {
		for id := range keys {
			active = id
		}
	}
	return NewKeyring(keys, active)
}

// ActiveID is the id of the key that seals new values.
func (k *Keyring) ActiveID() string { return k.active }

// IDs lists the key ids, sorted.
func (k *Keyring) IDs() []string {
	out := make([]string, 0, len(k.keys))
	for id := range k.keys {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func gcm(key []byte) (cipher.AEAD, error) {
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func seal(key, plain, aad []byte) ([]byte, error) {
	g, err := gcm(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, g.NonceSize(), g.NonceSize()+len(plain)+g.Overhead())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	return g.Seal(nonce, nonce, plain, aad), nil
}

func open(key, boxed, aad []byte) ([]byte, error) {
	g, err := gcm(key)
	if err != nil {
		return nil, err
	}
	if len(boxed) < g.NonceSize()+g.Overhead() {
		return nil, ErrOpen
	}
	plain, err := g.Open(nil, boxed[:g.NonceSize()], boxed[g.NonceSize():], aad)
	if err != nil {
		return nil, ErrOpen
	}
	return plain, nil
}

// wrapAAD binds the wrapped data key to the key id and the owner.
func wrapAAD(keyID string, aad []byte) []byte {
	return append([]byte("dek:"+keyID+":"), aad...)
}

// Seal encrypts plain under a new data key wrapped by the active master key. aad names the owner of the secret
// (for example the tenant id and the kind); Open needs the same bytes.
func (k *Keyring) Seal(plain, aad []byte) (Sealed, error) {
	dek := make([]byte, KeySize)
	if _, err := rand.Read(dek); err != nil {
		return Sealed{}, fmt.Errorf("secretbox: random: %w", err)
	}
	ct, err := seal(dek, plain, aad)
	if err != nil {
		return Sealed{}, fmt.Errorf("secretbox: seal: %w", err)
	}
	w, err := seal(k.keys[k.active], dek, wrapAAD(k.active, aad))
	if err != nil {
		return Sealed{}, fmt.Errorf("secretbox: wrap: %w", err)
	}
	return Sealed{KeyID: k.active, WrappedDEK: w, Ciphertext: ct}, nil
}

func (k *Keyring) dek(s Sealed, aad []byte) ([]byte, error) {
	key, ok := k.keys[s.KeyID]
	if !ok {
		return nil, fmt.Errorf("%w %q", ErrUnknownKey, s.KeyID)
	}
	return open(key, s.WrappedDEK, wrapAAD(s.KeyID, aad))
}

// Open decrypts a sealed value. A wrong key, wrong aad or damaged bytes all return ErrOpen.
func (k *Keyring) Open(s Sealed, aad []byte) ([]byte, error) {
	dek, err := k.dek(s, aad)
	if err != nil {
		return nil, err
	}
	return open(dek, s.Ciphertext, aad)
}

// Rewrap wraps the data key of s with the active master key and keeps the ciphertext as it is. It is the rotation
// step: after it, the old master key is no longer needed for s.
func (k *Keyring) Rewrap(s Sealed, aad []byte) (Sealed, error) {
	dek, err := k.dek(s, aad)
	if err != nil {
		return Sealed{}, err
	}
	w, err := seal(k.keys[k.active], dek, wrapAAD(k.active, aad))
	if err != nil {
		return Sealed{}, fmt.Errorf("secretbox: wrap: %w", err)
	}
	return Sealed{KeyID: k.active, WrappedDEK: w, Ciphertext: s.Ciphertext}, nil
}
