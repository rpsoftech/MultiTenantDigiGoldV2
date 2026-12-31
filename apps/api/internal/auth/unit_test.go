package auth_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
)

func TestPasswordHashAndVerify(t *testing.T) {
	h, err := auth.HashPassword(goodPassword)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$") || strings.Contains(h, goodPassword) {
		t.Fatalf("bad hash %q", h)
	}
	if !auth.VerifyPassword(goodPassword, h) {
		t.Fatal("right password rejected")
	}
	if auth.VerifyPassword("wrong password!", h) {
		t.Fatal("wrong password accepted")
	}
	h2, _ := auth.HashPassword(goodPassword)
	if h == h2 {
		t.Fatal("hashes must be salted")
	}
}

func TestWeakPasswordRejected(t *testing.T) {
	if _, err := auth.HashPassword("short"); !errors.Is(err, auth.ErrWeakPassword) {
		t.Fatalf("got %v", err)
	}
}

func TestVerifyPasswordRejectsMalformedHashes(t *testing.T) {
	for _, h := range []string{
		"", "plain", "$argon2id$v=19$m=19456,t=2,p=1$bad", "$bcrypt$v=19$m=1,t=1,p=1$AAAA$AAAA",
		"$argon2id$v=19$m=999999999,t=2,p=1$AAAA$AAAA", "$argon2id$v=19$m=19456,t=0,p=1$AAAA$AAAA",
		"$argon2id$v=19$m=19456,t=2,p=1$!!!$!!!",
	} {
		if auth.VerifyPassword("whatever", h) {
			t.Errorf("accepted %q", h)
		}
	}
}

func TestNormalizePhone(t *testing.T) {
	good := map[string]string{
		"9876543210": "9876543210", "+91 98765-43210": "9876543210", "919876543210": "9876543210",
		"09876543210": "9876543210", " 6000000000 ": "6000000000",
	}
	for in, want := range good {
		if got, ok := auth.NormalizePhone(in); !ok || got != want {
			t.Errorf("%q -> %q %v, want %q", in, got, ok, want)
		}
	}
	for _, in := range []string{"", "12345", "5876543210", "98765432100", "98765abc10", "+1 9876543210", "98765 43210 99"} {
		if got, ok := auth.NormalizePhone(in); ok {
			t.Errorf("%q accepted as %q", in, got)
		}
	}
}

func TestNewServiceValidation(t *testing.T) {
	if _, err := auth.NewService(nil, nil, auth.Config{}, nil); err == nil {
		t.Fatal("expected error for missing dependencies")
	}
}
