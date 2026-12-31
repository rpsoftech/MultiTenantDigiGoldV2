package webhooks

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSignKnownVector(t *testing.T) {
	// Computed independently of this code:
	//   printf '1700000000.{"a":1}' | openssl dgst -sha256 -hmac whsec_test
	const want = "v1=38877139021993b830af32feea6e18a8da83eb2f6e49ee50bd9e4cf4ca4d3789"
	if got := Sign("whsec_test", 1700000000, []byte(`{"a":1}`)); got != want {
		t.Fatalf("Sign = %s, want %s", got, want)
	}
}

func TestSignDependsOnEveryInput(t *testing.T) {
	base := Sign("whsec_a", 100, []byte("body"))
	for name, other := range map[string]string{
		"secret": Sign("whsec_b", 100, []byte("body")), "timestamp": Sign("whsec_a", 101, []byte("body")),
		"body": Sign("whsec_a", 100, []byte("bodY")),
	} {
		if other == base {
			t.Errorf("changing the %s did not change the signature", name)
		}
	}
}

func TestVerify(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	body := []byte(`{"id":"e1"}`)
	ts := strconv.FormatInt(now.Unix(), 10)
	good := Sign("whsec_x", now.Unix(), body)

	if err := Verify("whsec_x", ts, good, body, now, ReplayWindow); err != nil {
		t.Fatalf("valid signature: %v", err)
	}
	// Two signatures in one header (a rotation overlap): one match is enough.
	if err := Verify("whsec_x", ts, "v1=00 "+good, body, now, ReplayWindow); err != nil {
		t.Fatalf("one of two: %v", err)
	}
	cases := map[string]struct {
		secret, ts, sig string
		body            []byte
		now             time.Time
		want            error
	}{
		"wrong secret":   {"whsec_y", ts, good, body, now, ErrBadSignature},
		"tampered body":  {"whsec_x", ts, good, []byte(`{"id":"e2"}`), now, ErrBadSignature},
		"empty sig":      {"whsec_x", ts, "", body, now, ErrBadSignature},
		"old signature":  {"whsec_x", ts, good, body, now.Add(ReplayWindow + time.Second), ErrStale},
		"future":         {"whsec_x", ts, good, body, now.Add(-ReplayWindow - time.Second), ErrStale},
		"not a number":   {"whsec_x", "yesterday", good, body, now, ErrBadTimestamp},
		"empty ts":       {"whsec_x", "", good, body, now, ErrBadTimestamp},
		"replayed later": {"whsec_x", ts, good, body, now.Add(time.Hour), ErrStale},
	}
	for name, c := range cases {
		if err := Verify(c.secret, c.ts, c.sig, c.body, c.now, ReplayWindow); err != c.want {
			t.Errorf("%s: got %v, want %v", name, err, c.want)
		}
	}
	// A new timestamp with an old signature does not verify: the timestamp is signed.
	if err := Verify("whsec_x", strconv.FormatInt(now.Unix()+1, 10), good, body, now, ReplayWindow); err != ErrBadSignature {
		t.Errorf("moved timestamp: %v", err)
	}
	// Edge of the window is inside.
	if err := Verify("whsec_x", ts, good, body, now.Add(ReplayWindow), ReplayWindow); err != nil {
		t.Errorf("at the edge: %v", err)
	}
}

func TestSecretNeverPrintsItself(t *testing.T) {
	s, hint, err := newSecret()
	if err != nil {
		t.Fatal(err)
	}
	v := s.Reveal()
	if !strings.HasPrefix(v, "whsec_") || len(v) != 6+64 || hint != "****"+v[len(v)-4:] {
		t.Fatalf("secret %q hint %q", v, hint)
	}
	var logs bytes.Buffer
	slog.New(slog.NewJSONHandler(&logs, nil)).Info("made", "secret", s)
	raw, _ := json.Marshal(map[string]any{"s": s})
	for what, text := range map[string]string{"%v": fmt.Sprintf("%v", s), "%s": fmt.Sprintf("%s", s), "%#v": fmt.Sprintf("%#v", s),
		"json": string(raw), "slog": logs.String()} {
		if strings.Contains(text, v[6:]) {
			t.Errorf("%s shows the secret: %s", what, text)
		}
	}
	s2, _, _ := newSecret()
	if s2 == s {
		t.Fatal("two secrets are equal")
	}
}
