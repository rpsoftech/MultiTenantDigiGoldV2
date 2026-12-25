package flowtest_test

import (
	"context"
	"net/http"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/flowtest"
)

const termsLink = "https://example.test/terms"

func publishTerms(t *testing.T, e *flowtest.Env, a admin, version, link string) flowtest.Resp {
	t.Helper()
	return pcall(t, e, a.token, http.MethodPost, "/terms", map[string]any{"version": version, "body_url": link})
}

// noKYC is a customer of e.A who has not been verified.
func noKYC(t *testing.T, e *flowtest.Env, phone string) flowtest.Session {
	t.Helper()
	c := e.Customer(t, e.A, phone)
	if _, err := e.DB.Admin.Exec(context.Background(),
		`UPDATE customers SET kyc_tier = 'none', kyc_provider = NULL, kyc_verified_at = NULL, first_name = 'Asha', last_name = 'Patel' WHERE uuid = $1::uuid`, c.UUID); err != nil {
		t.Fatal(err)
	}
	return c
}

func startKYC(t *testing.T, e *flowtest.Env, c flowtest.Session, key, version string) flowtest.Resp {
	t.Helper()
	return e.Call(t, c, "POST", "/v1/kyc/verifications", key, map[string]any{"pan": "ABCDE1234F", "terms_version": version, "consent": true})
}

func TestPublishedTermsLetACustomerStartKYC(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	first := noKYC(t, e, "9876520001")

	if r := startKYC(t, e, first, "terms-key-00", "v1"); r.Status == 201 {
		t.Fatalf("KYC started without terms: %v", r.Body)
	}
	if r := publishTerms(t, e, god, "v1", termsLink); r.Status != 403 || r.ErrCode() != "reverify_required" {
		t.Fatalf("without a fresh code: %d %v", r.Status, r.Body)
	}
	if r := pcall(t, e, god.token, http.MethodGet, "/terms", nil); r.Status != 200 || len(r.Body["items"].([]any)) != 0 {
		t.Fatalf("empty list: %d %v", r.Status, r.Body)
	}
	reverify(t, e, god)
	if r := publishTerms(t, e, god, "v1", termsLink); r.Status != 201 || r.Str("version") != "v1" || r.Str("body_url") != termsLink || r.Str("published_at") == "" {
		t.Fatalf("publish: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, first, "GET", "/v1/kyc/terms", "", nil); r.Status != 200 || r.Str("version") != "v1" || r.Str("body_url") != termsLink {
		t.Fatalf("customer terms: %d %v", r.Status, r.Body)
	}
	if r := startKYC(t, e, first, "terms-key-01", "v1"); r.Status != 201 {
		t.Fatalf("start: %d %v", r.Status, r.Body)
	}

	// A second version becomes the current one. The old consent stays and a new start must accept the new one.
	if r := publishTerms(t, e, god, "v2.0-b", termsLink+"/2"); r.Status != 201 {
		t.Fatalf("publish v2: %d %v", r.Status, r.Body)
	}
	second := noKYC(t, e, "9876520002")
	if r := e.Call(t, second, "GET", "/v1/kyc/terms", "", nil); r.Str("version") != "v2.0-b" {
		t.Fatalf("current: %v", r.Body)
	}
	if r := startKYC(t, e, second, "terms-key-02", "v1"); r.Status != 400 {
		t.Fatalf("start on the old version: %d %v", r.Status, r.Body)
	}
	if r := startKYC(t, e, second, "terms-key-03", "v2.0-b"); r.Status != 201 {
		t.Fatalf("start on the new version: %d %v", r.Status, r.Body)
	}
	// A retry of a call made before the new version still answers with its first attempt.
	if r := startKYC(t, e, first, "terms-key-01", "v1"); r.Status != 200 {
		t.Fatalf("replay: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM customer_consents c JOIN terms_versions t ON t.id = c.terms_version_id WHERE t.version = 'v1'`); n != 1 {
		t.Fatalf("%d consents for the old version", n)
	}
	r := pcall(t, e, god.token, http.MethodGet, "/terms", nil)
	items := r.Body["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["version"] != "v2.0-b" {
		t.Fatalf("list: %v", r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'terms_published' AND actor_type = 'platform' AND actor_id = $1
		AND tenant_id IS NULL AND entity = 'terms_version'`, god.id); n != 2 {
		t.Fatalf("%d audit rows", n)
	}
}

func TestPublishedTermsAreNeverChanged(t *testing.T) {
	e := flowtest.New(t)
	god := signUp(t, e, "boss@platform.test", auth.PlatformGod)
	reverify(t, e, god)
	if r := publishTerms(t, e, god, "2026-12", termsLink); r.Status != 201 {
		t.Fatalf("publish: %d %v", r.Status, r.Body)
	}
	if r := publishTerms(t, e, god, "2026-12", termsLink+"/other"); r.Status != 409 || r.ErrCode() != "terms_exists" {
		t.Fatalf("same version again: %d %v", r.Status, r.Body)
	}
	for name, in := range map[string][2]string{
		"no version":    {"", termsLink},
		"space":         {"v 1", termsLink},
		"slash":         {"v/1", termsLink},
		"long version":  {"123456789012345678901234567890123456789012345678901", termsLink},
		"http":          {"v9", "http://example.test/terms"},
		"no host":       {"v9", "https:///terms"},
		"not a link":    {"v9", "terms"},
		"script":        {"v9", "javascript:alert(1)"},
		"with password": {"v9", "https://user:secret@example.test/terms"},
		"with space":    {"v9", "https://example.test/a b"},
	} {
		if r := publishTerms(t, e, god, in[0], in[1]); r.Status != 400 {
			t.Errorf("%s: %d %v", name, r.Status, r.Body)
		}
	}
	if n := e.Count(t, `SELECT count(*) FROM terms_versions WHERE body_url = $1`, termsLink); n != 1 || e.Count(t, `SELECT count(*) FROM terms_versions`) != 1 {
		t.Fatal("a refused publish changed the table")
	}
	if n := audits(t, e, "terms_published"); n != 1 {
		t.Fatalf("%d audit rows", n)
	}
}

func TestOnlyGodUsersReachTerms(t *testing.T) {
	e := flowtest.New(t)
	sup := signUp(t, e, "help@platform.test", auth.PlatformSupport)
	reverify(t, e, sup)
	owner := e.Staff(t, e.A, "owner@a.test", auth.RoleOwner)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		body := map[string]any{"version": "v1", "body_url": termsLink}
		if r := pcall(t, e, sup.token, method, "/terms", body); r.Status != 403 {
			t.Errorf("%s as support: %d %v", method, r.Status, r.Body)
		}
		if r := e.CallTenant(t, e.A, owner.Token, method, "/platform/v1/terms", "", body); r.Status != 401 {
			t.Errorf("%s as a shop owner: %d %v", method, r.Status, r.Body)
		}
	}
	if n := e.Count(t, `SELECT count(*) FROM terms_versions`); n != 0 {
		t.Fatalf("%d terms written by refused calls", n)
	}
}
