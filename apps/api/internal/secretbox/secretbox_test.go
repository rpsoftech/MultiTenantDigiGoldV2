package secretbox

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
)

func key(t *testing.T) []byte {
	t.Helper()
	b := make([]byte, KeySize)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return b
}

func ring(t *testing.T, active string, ids ...string) *Keyring {
	t.Helper()
	m := map[string][]byte{}
	for _, id := range ids {
		m[id] = key(t)
	}
	k, err := NewKeyring(m, active)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestRoundTrip(t *testing.T) {
	k := ring(t, "k1", "k1")
	secret := []byte(`{"token":"s3cr3t-value"}`)
	s, err := k.Seal(secret, []byte("t1|whatsapp"))
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(s.Ciphertext, []byte("s3cr3t")) || bytes.Contains(s.WrappedDEK, []byte("s3cr3t")) {
		t.Fatal("plaintext visible in sealed bytes")
	}
	got, err := k.Open(s, []byte("t1|whatsapp"))
	if err != nil || !bytes.Equal(got, secret) {
		t.Fatalf("open = %q, %v", got, err)
	}
}

func TestSealTwiceDiffers(t *testing.T) {
	k := ring(t, "k1", "k1")
	a, _ := k.Seal([]byte("x"), nil)
	b, _ := k.Seal([]byte("x"), nil)
	if bytes.Equal(a.Ciphertext, b.Ciphertext) || bytes.Equal(a.WrappedDEK, b.WrappedDEK) {
		t.Fatal("two seals of the same value are identical: nonce or data key reused")
	}
}

func TestWrongKeyFails(t *testing.T) {
	a := ring(t, "k1", "k1")
	b := ring(t, "k1", "k1") // same id, other key bytes
	s, _ := a.Seal([]byte("secret"), []byte("aad"))
	if _, err := b.Open(s, []byte("aad")); !errors.Is(err, ErrOpen) {
		t.Fatalf("wrong key: %v, want ErrOpen", err)
	}
	c := ring(t, "other", "other")
	if _, err := c.Open(s, []byte("aad")); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("unknown key id: %v, want ErrUnknownKey", err)
	}
}

func TestWrongAADAndTamperFail(t *testing.T) {
	k := ring(t, "k1", "k1")
	s, _ := k.Seal([]byte("secret"), []byte("t1|payment"))
	if _, err := k.Open(s, []byte("t2|payment")); !errors.Is(err, ErrOpen) {
		t.Fatalf("moved to another owner: %v, want ErrOpen", err)
	}
	s.Ciphertext[len(s.Ciphertext)-1] ^= 1
	if _, err := k.Open(s, []byte("t1|payment")); !errors.Is(err, ErrOpen) {
		t.Fatalf("tampered: %v, want ErrOpen", err)
	}
	if _, err := k.Open(Sealed{KeyID: "k1"}, nil); !errors.Is(err, ErrOpen) {
		t.Fatalf("empty: %v, want ErrOpen", err)
	}
}

func TestRotation(t *testing.T) {
	old := key(t)
	next := key(t)
	before, _ := NewKeyring(map[string][]byte{"k1": old}, "k1")
	s, _ := before.Seal([]byte("secret"), []byte("a"))
	after, _ := NewKeyring(map[string][]byte{"k1": old, "k2": next}, "k2")
	// Still opens with both keys present.
	if got, err := after.Open(s, []byte("a")); err != nil || string(got) != "secret" {
		t.Fatalf("open under old key: %q %v", got, err)
	}
	r, err := after.Rewrap(s, []byte("a"))
	if err != nil || r.KeyID != "k2" || !bytes.Equal(r.Ciphertext, s.Ciphertext) {
		t.Fatalf("rewrap = %+v, %v", r, err)
	}
	// The retired key is no longer needed.
	only, _ := NewKeyring(map[string][]byte{"k2": next}, "k2")
	if got, err := only.Open(r, []byte("a")); err != nil || string(got) != "secret" {
		t.Fatalf("open after rotation: %q %v", got, err)
	}
	if _, err := only.Open(s, []byte("a")); !errors.Is(err, ErrUnknownKey) {
		t.Fatalf("old sealed value with retired key: %v", err)
	}
}

func TestParseKeys(t *testing.T) {
	k1, k2 := key(t), key(t)
	spec := "a:" + base64.StdEncoding.EncodeToString(k1) + ", b:" + base64.URLEncoding.EncodeToString(k2)
	r, err := ParseKeys(spec, "b")
	if err != nil || r.ActiveID() != "b" || len(r.IDs()) != 2 {
		t.Fatalf("parse: %v %v", r, err)
	}
	for name, bad := range map[string]string{
		"short key":  "a:" + base64.StdEncoding.EncodeToString([]byte("short")),
		"not base64": "a:***",
		"no colon":   "abc",
		"dup":        "a:" + base64.StdEncoding.EncodeToString(k1) + ",a:" + base64.StdEncoding.EncodeToString(k2),
		"empty":      "",
	} {
		if _, err := ParseKeys(bad, "a"); err == nil {
			t.Errorf("%s: want error", name)
		}
	}
	if _, err := ParseKeys("a:"+base64.StdEncoding.EncodeToString(k1), "zzz"); err == nil {
		t.Error("active key missing from the ring must fail")
	}
	// A single key needs no explicit active id.
	if r, err := ParseKeys("a:"+base64.StdEncoding.EncodeToString(k1), ""); err != nil || r.ActiveID() != "a" {
		t.Errorf("single key: %v %v", r, err)
	}
	// Errors never echo key material.
	_, err = ParseKeys("a:"+base64.StdEncoding.EncodeToString([]byte("tiny")), "a")
	if err == nil || strings.Contains(err.Error(), base64.StdEncoding.EncodeToString([]byte("tiny"))) {
		t.Errorf("error leaks key: %v", err)
	}
}
