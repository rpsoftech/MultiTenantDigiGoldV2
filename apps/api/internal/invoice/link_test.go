package invoice

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestLinkRoundTripAndExpiry(t *testing.T) {
	s := Signer{Key: DeriveKey([]byte("0123456789abcdef0123456789abcdef"))}
	now := time.Unix(1_800_000_000, 0).UTC()
	want := LinkTarget{TenantUUID: "t-1", Doc: DocInvoice, UUID: "d-1", Expires: now.Add(15 * time.Minute)}
	tok := s.Sign(want)
	got, err := s.Verify(tok, now)
	if err != nil || got != want {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := s.Verify(tok, want.Expires.Add(-time.Second)); err != nil {
		t.Fatalf("one second before expiry: %v", err)
	}
	if _, err := s.Verify(tok, want.Expires); !errors.Is(err, ErrLinkExpired) {
		t.Fatalf("at expiry: %v", err)
	}
}

func TestLinkRefusesTampering(t *testing.T) {
	s := Signer{Key: DeriveKey([]byte("0123456789abcdef0123456789abcdef"))}
	other := Signer{Key: DeriveKey([]byte("fedcba9876543210fedcba9876543210"))}
	now := time.Unix(1_800_000_000, 0).UTC()
	tok := s.Sign(LinkTarget{TenantUUID: "t-1", Doc: DocStatement, UUID: "d-1", Expires: now.Add(time.Hour)})
	body, sig, _ := strings.Cut(tok, ".")
	for name, bad := range map[string]string{
		"empty":         "",
		"no dot":        body,
		"other key":     other.Sign(LinkTarget{TenantUUID: "t-1", Doc: DocStatement, UUID: "d-1", Expires: now.Add(time.Hour)}),
		"swapped sig":   body + "." + sig[:len(sig)-2] + "AA",
		"changed body":  body[:len(body)-2] + "AA." + sig,
		"not base64":    "!!!." + sig,
		"huge":          strings.Repeat("a", 600) + "." + sig,
		"unknown doc":   Signer{Key: s.Key}.Sign(LinkTarget{TenantUUID: "t", Doc: "ledger", UUID: "d", Expires: now.Add(time.Hour)}),
		"extra section": body + "." + sig + ".x",
	} {
		if _, err := s.Verify(bad, now); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestDeriveKeyIsBoundToItsUse(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	k := DeriveKey(secret)
	if len(k) != 32 || string(k) == string(secret) {
		t.Fatalf("%x", k)
	}
	if DeriveKey(nil) != nil {
		t.Fatal("an empty secret must give no key")
	}
}

func TestListCursorIsOpaqueAndChecked(t *testing.T) {
	at := time.Date(2026, 9, 10, 6, 30, 0, 123456000, time.UTC)
	c := Cursor{At: at, UUID: "018f0000-0000-7000-8000-00000000000a"}
	enc := c.Encode()
	got, err := ParseCursor(enc)
	if err != nil || !got.At.Equal(at) || got.UUID != c.UUID {
		t.Fatalf("%+v %v", got, err)
	}
	for _, bad := range []string{"", "5", "12345", "!!!", strings.Repeat("A", 300), enc + "x", enc[:len(enc)-4],
		// well formed base64 of the wrong thing
		"MTIzfG5vdC1hLXV1aWQ", "LTV8MDE4ZjAwMDAtMDAwMC03MDAwLTgwMDAtMDAwMDAwMDAwMDBh"} {
		if _, err := ParseCursor(bad); !errors.Is(err, ErrBadCursor) {
			t.Errorf("%q was accepted (%v)", bad, err)
		}
	}
}
