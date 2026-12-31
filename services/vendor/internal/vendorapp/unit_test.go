package vendorapp

import (
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestParseQuery(t *testing.T) {
	name, sql, err := parseQuery("-- name: Foo :one\r\nSELECT 1;\r\n")
	if err != nil || name != "Foo" || sql != "SELECT 1" {
		t.Fatalf("%q %q %v", name, sql, err)
	}
	for _, bad := range []string{"SELECT 1", "-- name: Foo\nSELECT 1", "-- name: Foo :one\n  ;"} {
		if _, _, err := parseQuery(bad); err == nil {
			t.Fatalf("%q should fail", bad)
		}
	}
}

func TestEveryQueryFileIsLoaded(t *testing.T) {
	if len(queries) < 20 {
		t.Fatalf("only %d queries loaded", len(queries))
	}
	defer func() {
		if recover() == nil {
			t.Fatal("unknown query must panic")
		}
	}()
	sqlText("NoSuchQuery")
}

func TestAmountPaiseIsIntegerAndRoundsHalfUp(t *testing.T) {
	cases := []struct{ mg, rate, want int64 }{
		{1000, 7_500_000, 7_500_000}, // 1 g
		{1, 7_500_000, 7_500},        // 1 mg
		{1, 499, 0},                  // 0.499 paise rounds down
		{1, 500, 1},                  // 0.5 rounds up
		{999, 1, 1},                  // 0.999
		{MaxQuantityMg, MaxRatePaiseG, MaxQuantityMg / 1000 * MaxRatePaiseG}, // largest order, no overflow
	}
	for _, c := range cases {
		if got := AmountPaise(c.mg, c.rate); got != c.want {
			t.Errorf("AmountPaise(%d,%d)=%d want %d", c.mg, c.rate, got, c.want)
		}
	}
}

func TestSignAndVerify(t *testing.T) {
	q := url.Values{"metal": {"gold"}, "limit": {"5"}}
	body := []byte(`{"a":1}`)
	sig := Sign("s3cret", 1700000000, "post", "/v1/orders", q, body)
	if !Verify("s3cret", 1700000000, "POST", "/v1/orders", q, body, sig) {
		t.Fatal("good signature rejected")
	}
	// Every part of the request is covered.
	bad := map[string]bool{
		"secret": Verify("other", 1700000000, "POST", "/v1/orders", q, body, sig),
		"time":   Verify("s3cret", 1700000001, "POST", "/v1/orders", q, body, sig),
		"method": Verify("s3cret", 1700000000, "GET", "/v1/orders", q, body, sig),
		"path":   Verify("s3cret", 1700000000, "POST", "/v1/orders/x", q, body, sig),
		"query":  Verify("s3cret", 1700000000, "POST", "/v1/orders", url.Values{"metal": {"silver"}}, body, sig),
		"body":   Verify("s3cret", 1700000000, "POST", "/v1/orders", q, []byte(`{"a":2}`), sig),
		"hex":    Verify("s3cret", 1700000000, "POST", "/v1/orders", q, body, "zz"),
		"empty":  Verify("s3cret", 1700000000, "POST", "/v1/orders", q, body, ""),
	}
	for k, ok := range bad {
		if ok {
			t.Errorf("tampered %s accepted", k)
		}
	}
	// Query order does not matter.
	if !Verify("s3cret", 1700000000, "POST", "/v1/orders", url.Values{"limit": {"5"}, "metal": {"gold"}}, body, sig) {
		t.Error("query order changed the signature")
	}
}

func TestSignRequestSetsHeaders(t *testing.T) {
	req, _ := http.NewRequest("GET", "http://x/v1/rates/latest?metal=gold", nil)
	SignRequest(req, "vk_1", "sec", time.Unix(1700000000, 0), nil)
	if req.Header.Get(HeaderKey) != "vk_1" || req.Header.Get(HeaderTimestamp) != "1700000000" {
		t.Fatalf("%v", req.Header)
	}
	if !Verify("sec", 1700000000, "GET", "/v1/rates/latest", req.URL.Query(), nil, req.Header.Get(HeaderSignature)) {
		t.Fatal("reference signer and verifier disagree")
	}
}

func TestSecretBox(t *testing.T) {
	if _, err := NewSecretBox("short"); err == nil {
		t.Fatal("short key accepted")
	}
	b, err := NewSecretBox(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	if err != nil {
		t.Fatal(err)
	}
	sealed, _ := b.Seal([]byte("secret"), []byte("vk_a"))
	if got, err := b.Open(sealed, []byte("vk_a")); err != nil || string(got) != "secret" {
		t.Fatalf("%q %v", got, err)
	}
	if _, err := b.Open(sealed, []byte("vk_b")); err == nil {
		t.Fatal("ciphertext moved to another key id opened")
	}
	sealed[len(sealed)-1] ^= 1
	if _, err := b.Open(sealed, []byte("vk_a")); err == nil {
		t.Fatal("tampered ciphertext opened")
	}
	if _, err := b.Open([]byte("x"), nil); err == nil {
		t.Fatal("short ciphertext opened")
	}
	k1, s1, _ := newCredential()
	k2, s2, _ := newCredential()
	if k1 == k2 || s1 == s2 || !strings.HasPrefix(k1, "vk_") || len(s1) != 64 {
		t.Fatal("credentials are not random")
	}
}

func TestRequestHashIgnoresFormattingNotContent(t *testing.T) {
	a := requestHash(OrderRequest{Metal: "gold", QuantityMg: 5, Reference: "r"})
	if string(a) != string(requestHash(OrderRequest{Metal: "gold", QuantityMg: 5, Reference: "r"})) {
		t.Fatal("same request, different hash")
	}
	for _, o := range []OrderRequest{{Metal: "silver", QuantityMg: 5, Reference: "r"}, {Metal: "gold", QuantityMg: 6, Reference: "r"}, {Metal: "gold", QuantityMg: 5}} {
		if string(a) == string(requestHash(o)) {
			t.Fatalf("%+v collides", o)
		}
	}
}

func TestIdemKeyRules(t *testing.T) {
	for k, want := range map[string]bool{"": false, "short": false, "12345678": true, strings.Repeat("a", 128): true,
		strings.Repeat("a", 129): false, "has space 123": false, "tab\t12345": false, "ünicode123": false} {
		if validIdemKey(k) != want {
			t.Errorf("%q: want %v", k, want)
		}
	}
}

func TestLoadConfig(t *testing.T) {
	key := base64.StdEncoding.EncodeToString(make([]byte, 32))
	env := func(m map[string]string) func(string) string { return func(k string) string { return m[k] } }
	good := map[string]string{"DATABASE_URL": "postgres://x", "VENDOR_SECRET_KEY": key}
	c, err := LoadConfig(env(good))
	if err != nil || c.ReplayWindow != 5*time.Minute || c.HTTPAddr != ":8082" || c.DatabaseRole != "digigold_app" || c.OperatorPassword != "" {
		t.Fatalf("%+v %v", c, err)
	}
	with := func(k, v string) map[string]string {
		m := map[string]string{}
		for a, b := range good {
			m[a] = b
		}
		m[k] = v
		return m
	}
	for name, m := range map[string]map[string]string{
		"no database":   with("DATABASE_URL", ""),
		"no key":        with("VENDOR_SECRET_KEY", ""),
		"short key":     with("VENDOR_SECRET_KEY", "abc"),
		"bad window":    with("VENDOR_REPLAY_WINDOW_SECONDS", "x"),
		"zero window":   with("VENDOR_REPLAY_WINDOW_SECONDS", "0"),
		"bad max age":   with("VENDOR_RATE_MAX_AGE_SECONDS", "-1"),
		"url no token":  with("VENDOR_RATES_URL", "http://rates"),
		"weak operator": with("VENDOR_OPERATOR_PASSWORD", "short"),
	} {
		if _, err := LoadConfig(env(m)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	m := with("VENDOR_RATES_URL", "http://rates:8081/")
	m["VENDOR_RATES_TOKEN"] = "t"
	if c, err := LoadConfig(env(m)); err != nil || c.RatesURL != "http://rates:8081" {
		t.Fatalf("%+v %v", c, err)
	}
}
