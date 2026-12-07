package vendorapp

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSignedRequestRules(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	h.rate(Gold, 7_500_000)
	body := OrderRequest{Metal: Gold, QuantityMg: 10}
	bad := func(name string, r resp, wantCode string) {
		t.Helper()
		if r.Status != 401 || r.code(t) != wantCode {
			t.Errorf("%s: %d %s", name, r.Status, r.Body)
		}
	}

	// A good request first, so we know the rest fail for the reason named.
	if r := h.call(a, "POST", "/v1/orders", body, idem("key-sig-0001")); r.Status != 201 {
		t.Fatalf("baseline %d %s", r.Status, r.Body)
	}

	wrong := a
	wrong.Secret = strings.Repeat("0", 64)
	bad("wrong secret", h.call(wrong, "POST", "/v1/orders", body, idem("key-sig-0002")), "unauthorized")
	unknown := a
	unknown.KeyID = "vk_doesnotexist"
	unknownResp := h.call(unknown, "POST", "/v1/orders", body, idem("key-sig-0003"))
	bad("unknown key", unknownResp, "unauthorized")
	wrongResp := h.call(wrong, "POST", "/v1/orders", body, idem("key-sig-0003"))
	if string(unknownResp.Body) != string(wrongResp.Body) {
		t.Error("unknown key and wrong secret answer differently: key ids could be probed")
	}

	// Expired and future timestamps.
	bad("expired", h.callAt(a, time.Now().Add(-6*time.Minute), "POST", "/v1/orders", body, idem("key-sig-0004")), "timestamp_out_of_window")
	bad("future", h.callAt(a, time.Now().Add(6*time.Minute), "POST", "/v1/orders", body, idem("key-sig-0004")), "timestamp_out_of_window")
	if r := h.callAt(a, time.Now().Add(-4*time.Minute), "GET", "/v1/orders", nil, nil); r.Status != 200 {
		t.Errorf("inside the window: %d", r.Status)
	}

	// Replaying a captured request after the window fails even though the signature was once valid.
	captured := time.Now().Add(-10 * time.Minute)
	bad("replayed capture", h.callAt(a, captured, "GET", "/v1/orders", nil, nil), "timestamp_out_of_window")

	// A valid signature with the timestamp header edited.
	req, _ := http.NewRequest("GET", h.api.URL+"/v1/orders", nil)
	SignRequest(req, a.KeyID, a.Secret, time.Now(), nil)
	req.Header.Set(HeaderTimestamp, strconv.FormatInt(time.Now().Add(time.Second).Unix(), 10))
	bad("edited timestamp", do(t, req), "unauthorized")

	// Body, path and query are covered by the signature.
	signed := []byte(`{"metal":"gold","quantity_mg":10}`)
	sent := `{"metal":"gold","quantity_mg":99}`
	req, _ = http.NewRequest("POST", h.api.URL+"/v1/orders", strings.NewReader(sent))
	SignRequest(req, a.KeyID, a.Secret, time.Now(), signed)
	req.Header.Set("Idempotency-Key", "key-sig-0005")
	bad("tampered body", do(t, req), "unauthorized")
	req, _ = http.NewRequest("GET", h.api.URL+"/v1/rates/latest?metal=gold", nil)
	SignRequest(req, a.KeyID, a.Secret, time.Now(), nil)
	req.URL.RawQuery = "metal=silver"
	bad("tampered query", do(t, req), "unauthorized")
	req, _ = http.NewRequest("GET", h.api.URL+"/v1/orders", nil)
	SignRequest(req, a.KeyID, a.Secret, time.Now(), nil)
	req.URL.Path = "/v1/settlements"
	bad("tampered path", do(t, req), "unauthorized")
	req, _ = http.NewRequest("GET", h.api.URL+"/v1/orders", nil)
	SignRequest(req, a.KeyID, a.Secret, time.Now(), nil)
	req.Method = "POST"
	bad("tampered method", do(t, req), "unauthorized")

	// Missing or malformed headers.
	for name, mut := range map[string]func(*http.Request){
		"no key":        func(r *http.Request) { r.Header.Del(HeaderKey) },
		"no signature":  func(r *http.Request) { r.Header.Del(HeaderSignature) },
		"no timestamp":  func(r *http.Request) { r.Header.Del(HeaderTimestamp) },
		"bad timestamp": func(r *http.Request) { r.Header.Set(HeaderTimestamp, "yesterday") },
		"non hex sig":   func(r *http.Request) { r.Header.Set(HeaderSignature, "not hex") },
	} {
		req, _ = http.NewRequest("GET", h.api.URL+"/v1/orders", nil)
		SignRequest(req, a.KeyID, a.Secret, time.Now(), nil)
		mut(req)
		bad(name, do(t, req), "unauthorized")
	}
	if r := do(t, mustReq("GET", h.api.URL+"/v1/orders")); r.Status != 401 {
		t.Errorf("unsigned: %d", r.Status)
	}
	if n := h.count("vendor_purchases", "true"); n != 1 {
		t.Fatalf("a refused request created an order: %d rows", n)
	}
}

func TestRevokedCredentialStopsWorking(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	if r := h.call(a, "GET", "/v1/orders", nil, nil); r.Status != 200 {
		t.Fatal(r.Status)
	}
	c, err := h.svc.RevokeClient(context.Background(), "op", a.ID, mustClientUUID(t, h, a))
	if err != nil || c.Active || c.RevokedAt == nil {
		t.Fatalf("%+v %v", c, err)
	}
	if r := h.call(a, "GET", "/v1/orders", nil, nil); r.Status != 401 {
		t.Fatalf("revoked key: %d", r.Status)
	}
	// Revoking again is harmless and keeps the first revoke time.
	c2, err := h.svc.RevokeClient(context.Background(), "op", a.ID, c.UUID)
	if err != nil || !c2.RevokedAt.Equal(*c.RevokedAt) {
		t.Fatalf("%+v %v", c2, err)
	}
	if _, err := h.svc.RevokeClient(context.Background(), "op", a.ID, "00000000-0000-0000-0000-000000000000"); err != ErrNotFound {
		t.Fatalf("%v", err)
	}
	if _, err := h.svc.RevokeClient(context.Background(), "op", a.ID, "garbage"); err != ErrNotFound {
		t.Fatalf("%v", err)
	}
}

func TestSecretsAreEncryptedAtRest(t *testing.T) {
	h := newHarness(t)
	a := h.tenant("A", "active")
	var enc []byte
	if err := h.admin.QueryRow(context.Background(), "SELECT secret_enc FROM vendor_clients WHERE key_id = $1", a.KeyID).Scan(&enc); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(enc), a.Secret) || len(enc) < 40 {
		t.Fatal("secret is stored in the clear")
	}
	// Moving a ciphertext to another credential row does not open it.
	b := h.tenant("B", "active")
	if _, err := h.admin.Exec(context.Background(), "UPDATE vendor_clients SET secret_enc = $1 WHERE key_id = $2", enc, b.KeyID); err != nil {
		t.Fatal(err)
	}
	if r := h.call(b, "GET", "/v1/orders", nil, nil); r.Status != 401 {
		t.Fatalf("swapped ciphertext: %d", r.Status)
	}
	if r := h.call(a, "GET", "/v1/orders", nil, nil); r.Status != 200 {
		t.Fatalf("original: %d", r.Status)
	}
}

func TestOperationalRoutesNeedNoSignature(t *testing.T) {
	h := newHarness(t)
	for _, p := range []string{"/healthz", "/readyz"} {
		if r := do(t, mustReq("GET", h.api.URL+p)); r.Status != 200 {
			t.Errorf("%s %d", p, r.Status)
		}
	}
}
