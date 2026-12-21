package apikeys

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

func TestGenerateShapeAndHash(t *testing.T) {
	k, err := Generate()
	if err != nil {
		t.Fatal(err)
	}
	plain := k.Plain.Reveal()
	if !strings.HasPrefix(plain, "dgk_"+k.Prefix+"_") || len(k.Prefix) != 8 {
		t.Fatalf("key shape: %q prefix %q", plain, k.Prefix)
	}
	if len(plain) != 4+8+1+64 {
		t.Fatalf("key length = %d", len(plain))
	}
	prefix, err := Parse(plain)
	if err != nil || prefix != k.Prefix {
		t.Fatalf("Parse = %q, %v", prefix, err)
	}
	if len(k.Hash) != 32 || bytes.Contains(k.Hash, []byte(plain)) {
		t.Fatal("hash must be 32 bytes and not the key")
	}
	if !Matches(plain, k.Hash) {
		t.Fatal("the key must match its own hash")
	}
	// One flipped character in the secret part does not match.
	bad := plain[:len(plain)-1] + map[bool]string{true: "1", false: "0"}[plain[len(plain)-1] == '0']
	if Matches(bad, k.Hash) {
		t.Fatal("a changed key must not match")
	}
	if Matches(plain, make([]byte, 32)) || Matches(plain, nil) {
		t.Fatal("a wrong or empty stored hash must not match")
	}
}

func TestGenerateIsRandom(t *testing.T) {
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		k, err := Generate()
		if err != nil {
			t.Fatal(err)
		}
		if seen[k.Plain.Reveal()] {
			t.Fatal("two generated keys are equal")
		}
		seen[k.Plain.Reveal()] = true
	}
}

func TestParseRejectsMalformed(t *testing.T) {
	k, _ := Generate()
	good := k.Plain.Reveal()
	for name, in := range map[string]string{
		"empty":         "",
		"no tag":        good[4:],
		"other tag":     "xxx_" + good[4:],
		"short":         good[:len(good)-1],
		"long":          good + "0",
		"upper prefix":  "dgk_" + strings.ToUpper(good[4:12]) + good[12:],
		"non hex":       good[:len(good)-1] + "g",
		"bad separator": good[:12] + "-" + good[13:],
		"prefix dash":   "dgk_ab-d1234" + good[12:],
	} {
		if _, err := Parse(in); err == nil {
			t.Errorf("%s: Parse(%q) accepted", name, in)
		}
	}
}

func TestSecretNeverPrintsItself(t *testing.T) {
	k, _ := Generate()
	plain := k.Plain.Reveal()
	var logBuf bytes.Buffer
	slog.New(slog.NewJSONHandler(&logBuf, nil)).Info("made", "key", k.Plain, "all", k)
	raw, _ := json.Marshal(map[string]any{"k": k.Plain})
	for what, text := range map[string]string{
		"%v": fmt.Sprintf("%v", k.Plain), "%s": fmt.Sprintf("%s", k.Plain), "%#v": fmt.Sprintf("%#v", k.Plain),
		"%+v of Key": fmt.Sprintf("%+v", k), "json": string(raw), "slog": logBuf.String(),
	} {
		if strings.Contains(text, plain) || strings.Contains(text, plain[13:]) {
			t.Errorf("%s shows the key: %s", what, text)
		}
	}
}

func TestNormalizeScopes(t *testing.T) {
	got, err := NormalizeScopes([]string{ScopeWebhooksWrite, ScopeWebhooksRead, ScopeWebhooksRead})
	if err != nil || len(got) != 2 || got[0] != ScopeWebhooksRead || got[1] != ScopeWebhooksWrite {
		t.Fatalf("got %v, %v", got, err)
	}
	for _, bad := range [][]string{nil, {}, {"admin"}, {ScopeWebhooksRead, "*"}, {""}} {
		if _, err := NormalizeScopes(bad); err == nil {
			t.Errorf("%v accepted", bad)
		}
	}
}
