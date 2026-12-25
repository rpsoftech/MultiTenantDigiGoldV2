package flowtest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/kyc"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

const (
	panA   = "ABCDE1234F"
	panB   = "QWERT9876Z"
	maskA  = "XXXXXX234F"
	termsV = "2026-12"
)

func (e *Env) seedTerms(t *testing.T, version string) {
	t.Helper()
	if _, err := e.DB.Admin.Exec(context.Background(),
		`INSERT INTO terms_versions (version, body_url) VALUES ($1, 'https://example.test/terms') ON CONFLICT DO NOTHING`, version); err != nil {
		t.Fatal(err)
	}
}

// unverified is a customer with no KYC, with the profile name KYC asks for.
func (e *Env) unverified(t *testing.T, phone string) Session {
	t.Helper()
	c := e.Customer(t, e.A, phone)
	if _, err := e.DB.Admin.Exec(context.Background(),
		`UPDATE customers SET kyc_tier = 'none', kyc_provider = NULL, kyc_verified_at = NULL, first_name = 'Asha', last_name = 'Patel'
		 WHERE uuid = $1::uuid`, c.UUID); err != nil {
		t.Fatal(err)
	}
	return c
}

func kycBody(pan string) map[string]any {
	return map[string]any{"pan": pan, "terms_version": termsV, "consent": true}
}

// textOfEverything is every row of every table as text, so a leak anywhere in storage is found.
func (e *Env) textOfEverything(t *testing.T) string {
	t.Helper()
	ctx := context.Background()
	rows, err := e.DB.Admin.Query(ctx, `SELECT tablename FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'schema_migrations'`)
	if err != nil {
		t.Fatal(err)
	}
	var tables []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		tables = append(tables, n)
	}
	rows.Close()
	var b strings.Builder
	for _, n := range tables {
		r, err := e.DB.Admin.Query(ctx, fmt.Sprintf(`SELECT x::text FROM %q x`, n))
		if err != nil {
			t.Fatalf("%s: %v", n, err)
		}
		for r.Next() {
			var s string
			if err := r.Scan(&s); err != nil {
				t.Fatal(err)
			}
			b.WriteString(n + ": " + s + "\n")
		}
		r.Close()
	}
	return b.String()
}

func (e *Env) messageKinds() []string {
	e.Notify.MessageCount() // flushes the consumer
	var out []string
	for _, m := range e.Notify.Messages {
		out = append(out, m.Kind)
	}
	return out
}

func TestKYCVerifiesAndRaisesLimit(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	cust := e.unverified(t, "9876510001")

	// Rs 60,000 is over the no-KYC limit and under the KYC limit; Rs 2.5 lakh is over both.
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 6_000_000, 0)); r.Status != 422 || r.ErrCode() != "kyc_required" {
		t.Fatalf("before KYC: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, cust, "GET", "/v1/kyc/terms", "", nil); r.Status != 200 || r.Str("version") != termsV {
		t.Fatalf("terms: %d %v", r.Status, r.Body)
	}
	r := e.Call(t, cust, "POST", "/v1/kyc/verifications", Key("kyc"), kycBody(panA))
	if r.Status != 201 || r.Str("status") != "verified" || r.Str("pan_masked") != maskA || r.Str("provider") != "fake" {
		t.Fatalf("verify: %d %v", r.Status, r.Body)
	}
	if _, leaked := r.Body["pan"]; leaked {
		t.Fatal("response holds the PAN")
	}
	st := e.Call(t, cust, "GET", "/v1/kyc", "", nil)
	if st.Status != 200 || st.Str("tier") != "full" || st.Str("pan_masked") != maskA {
		t.Fatalf("status: %d %v", st.Status, st.Body)
	}
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 6_000_000, 0)); r.Status != 201 {
		t.Fatalf("after KYC: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, staff, "POST", "/v1/counter/credits", Key("k"), credit(cust, "gold", 25_000_000, 0)); r.Status != 422 || r.ErrCode() != "over_limit" {
		t.Fatalf("over the KYC limit: %d %v", r.Status, r.Body)
	}

	// Stored proof: provider name and reference on the customer and on the attempt, consent with IP and version.
	var provider, ref, vref, pan string
	var verified bool
	if err := e.DB.Admin.QueryRow(context.Background(),
		`SELECT kyc_provider, kyc_provider_ref, kyc_pan_masked, kyc_verified_at IS NOT NULL FROM customers WHERE uuid = $1::uuid`, cust.UUID).
		Scan(&provider, &ref, &pan, &verified); err != nil || provider != "fake" || ref == "" || pan != maskA || !verified {
		t.Fatalf("customer row: %v %q %q %q %v", err, provider, ref, pan, verified)
	}
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT provider_ref FROM kyc_verifications WHERE uuid = $1::uuid`, r.Str("uuid")).Scan(&vref); err != nil || vref != ref {
		t.Fatalf("attempt ref %q vs %q: %v", vref, ref, err)
	}
	var ip, version string
	if err := e.DB.Admin.QueryRow(context.Background(),
		`SELECT host(c.ip), t.version FROM customer_consents c JOIN terms_versions t ON t.id = c.terms_version_id`).Scan(&ip, &version); err != nil || ip == "" || version != termsV {
		t.Fatalf("consent: %v %q %q", err, ip, version)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'kyc_verified'`); n != 1 {
		t.Fatalf("%d audit rows", n)
	}
	if kinds := e.messageKinds(); len(kinds) != 1 || kinds[0] != notify.KindKYCVerified {
		t.Fatalf("messages: %v", kinds)
	}
}

func TestKYCStoresNoFullNumberAnywhere(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	var buf bytes.Buffer
	e.KYC.Log = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	cust := e.unverified(t, "9876510002")

	e.KYCFake.Script = func(req kyc.VerifyRequest, call int) (kyc.Result, error) {
		switch call {
		case 1:
			return kyc.Result{}, errors.New("provider down for " + req.String())
		case 2:
			return kyc.Result{Verdict: kyc.Rejected, FailureCode: "invalid_pan"}, nil
		}
		return kyc.Result{Verdict: kyc.Verified, AadhaarLast4: "4321"}, nil
	}
	for i, pan := range []string{panB, panB, panA} {
		if r := e.Call(t, cust, "POST", "/v1/kyc/verifications", Key(fmt.Sprintf("k%d", i)), kycBody(pan)); r.Status != 201 {
			t.Fatalf("attempt %d: %d %v", i, r.Status, r.Body)
		}
	}
	e.Events.Settle(t)
	dump := e.textOfEverything(t)
	for _, secret := range []string{panA, panB, "ABCDE1234", "QWERT9876"} {
		if strings.Contains(dump, secret) {
			t.Errorf("storage holds %q", secret)
		}
		if strings.Contains(buf.String(), secret) {
			t.Errorf("log holds %q:\n%s", secret, buf.String())
		}
	}
	for _, m := range e.Notify.Messages {
		if strings.Contains(fmt.Sprint(m), panA) || strings.Contains(fmt.Sprint(m), panB) {
			t.Errorf("message holds a PAN: %v", m)
		}
	}
	if !strings.Contains(dump, "XXXXXX234F") || !strings.Contains(dump, "4321") {
		t.Error("masked values are missing from storage")
	}
}

func TestKYCDatabaseRefusesFullNumbers(t *testing.T) {
	e := New(t)
	cust := e.unverified(t, "9876510003")
	for _, sql := range []string{
		`UPDATE customers SET kyc_tier = 'full' WHERE uuid = $1::uuid`, // no provider, no time
		`UPDATE customers SET kyc_pan_masked = 'ABCDE1234F' WHERE uuid = $1::uuid`,
		`UPDATE customers SET kyc_aadhaar_last4 = '123456789012' WHERE uuid = $1::uuid`,
	} {
		if _, err := e.DB.Admin.Exec(context.Background(), sql, cust.UUID); err == nil {
			t.Errorf("accepted: %s", sql)
		}
	}
}

func TestKYCVerificationRowRefusesFullNumbers(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	cust := e.unverified(t, "9876510012")
	if r := e.Call(t, cust, "POST", "/v1/kyc/verifications", "row-key-0001", kycBody(panA)); r.Status != 201 {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	for _, sql := range []string{
		`UPDATE kyc_verifications SET pan_masked = 'ABCDE1234F'`,
		`UPDATE kyc_verifications SET aadhaar_last4 = '123456789012'`,
		`UPDATE kyc_verifications SET failure_code = 'Name Mismatch ABCDE1234F'`,
		`UPDATE kyc_verifications SET status = 'verified', provider_ref = NULL`,
	} {
		if _, err := e.DB.Admin.Exec(context.Background(), sql); err == nil {
			t.Errorf("accepted: %s", sql)
		}
	}
}

func TestKYCConsentIPIsCleaned(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	for i, c := range []struct{ in, want string }{
		{"", "0.0.0.0"}, {"not an ip", "0.0.0.0"}, {"203.0.113.7", "203.0.113.7"}, {" 2001:db8::1 ", "2001:db8::1"},
	} {
		cust := e.unverified(t, fmt.Sprintf("98765200%02d", i))
		p := auth.Principal{Type: auth.SubjectCustomer, SubjectUUID: cust.UUID, CustomerID: customerID(t, e, cust.UUID)}
		if _, err := e.KYC.Start(e.Ctx(e.A), p, kyc.StartInput{PAN: panA, TermsVersion: termsV, Consent: true, Key: fmt.Sprintf("ip-key-%04d", i)}, c.in); err != nil {
			t.Fatalf("ip %q: %v", c.in, err)
		}
		var got string
		if err := e.DB.Admin.QueryRow(context.Background(),
			`SELECT host(ip) FROM customer_consents WHERE customer_id = $1`, p.CustomerID).Scan(&got); err != nil || got != c.want {
			t.Errorf("ip %q stored as %q (%v), want %q", c.in, got, err, c.want)
		}
	}
}

func customerID(t *testing.T, e *Env, uuid string) int64 {
	t.Helper()
	var id int64
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT id FROM customers WHERE uuid = $1::uuid`, uuid).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestKYCIdempotentResubmission(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	cust := e.unverified(t, "9876510004")
	other := e.unverified(t, "9876510005")

	first := e.Call(t, cust, "POST", "/v1/kyc/verifications", "same-key-1", kycBody(panA))
	if first.Status != 201 {
		t.Fatalf("%d %v", first.Status, first.Body)
	}
	again := e.Call(t, cust, "POST", "/v1/kyc/verifications", "same-key-1", kycBody(panA))
	if again.Status != 200 || again.Str("uuid") != first.Str("uuid") || again.Str("status") != "verified" {
		t.Fatalf("replay: %d %v", again.Status, again.Body)
	}
	if e.KYCFake.Calls() != 1 {
		t.Fatalf("provider asked %d times", e.KYCFake.Calls())
	}
	if n := e.Count(t, `SELECT count(*) FROM kyc_verifications`); n != 1 {
		t.Fatalf("%d attempts", n)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'kyc_verified'`); n != 1 {
		t.Fatalf("%d audit rows", n)
	}
	if kinds := e.messageKinds(); len(kinds) != 1 {
		t.Fatalf("messages: %v", kinds)
	}
	if r := e.Call(t, cust, "POST", "/v1/kyc/verifications", "same-key-1", kycBody(panB)); r.Status != 409 || r.ErrCode() != "idempotency_key_reused" {
		t.Fatalf("other PAN, same key: %d %v", r.Status, r.Body)
	}
	// Another customer of the same tenant cannot replay or learn about the first customer's attempt.
	if r := e.Call(t, other, "POST", "/v1/kyc/verifications", "same-key-1", kycBody(panA)); r.Status != 409 {
		t.Fatalf("other customer, same key: %d %v", r.Status, r.Body)
	}
	// A new key after success: already verified.
	if r := e.Call(t, cust, "POST", "/v1/kyc/verifications", "new-key-0001", kycBody(panA)); r.Status != 409 || r.ErrCode() != "already_verified" {
		t.Fatalf("already verified: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, cust, "POST", "/v1/kyc/verifications", "", kycBody(panA)); r.Status != 400 || r.ErrCode() != "idempotency_key_required" {
		t.Fatalf("no key: %d %v", r.Status, r.Body)
	}
}

func TestKYCConcurrentSameKeyAsksProviderOnce(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	cust := e.unverified(t, "9876510006")
	var wg sync.WaitGroup
	codes := make([]int, 6)
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			codes[i] = e.Call(t, cust, "POST", "/v1/kyc/verifications", "race-key-001", kycBody(panA)).Status
		}()
	}
	wg.Wait()
	if e.KYCFake.Calls() != 1 {
		t.Fatalf("provider asked %d times (statuses %v)", e.KYCFake.Calls(), codes)
	}
	if n := e.Count(t, `SELECT count(*) FROM kyc_verifications`); n != 1 {
		t.Fatalf("%d attempts", n)
	}
}

func TestKYCProviderFailureAndRejection(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	cust := e.unverified(t, "9876510007")
	e.KYCFake.Script = func(_ kyc.VerifyRequest, call int) (kyc.Result, error) {
		switch call {
		case 1:
			return kyc.Result{}, errors.New("connection refused")
		case 2:
			return kyc.Result{Verdict: kyc.Rejected, FailureCode: "Not A Code!"}, nil
		}
		return kyc.Result{Verdict: kyc.Verified}, nil
	}

	r := e.Call(t, cust, "POST", "/v1/kyc/verifications", "fail-key-001", kycBody(panA))
	if r.Status != 201 || r.Str("status") != "failed" || r.Str("failure_code") != "provider_unavailable" {
		t.Fatalf("provider down: %d %v", r.Status, r.Body)
	}
	if st := e.Call(t, cust, "GET", "/v1/kyc", "", nil); st.Str("tier") != "none" {
		t.Fatalf("tier after outage: %v", st.Body)
	}
	if kinds := e.messageKinds(); len(kinds) != 0 {
		t.Fatalf("an outage must not message the customer: %v", kinds)
	}

	r = e.Call(t, cust, "POST", "/v1/kyc/verifications", "fail-key-002", kycBody(panA))
	if r.Status != 201 || r.Str("status") != "rejected" || r.Str("failure_code") != "verification_failed" {
		t.Fatalf("rejected: %d %v", r.Status, r.Body)
	}
	if kinds := e.messageKinds(); len(kinds) != 1 || kinds[0] != notify.KindKYCRejected {
		t.Fatalf("messages: %v", kinds)
	}
	// Consent was kept once, with the first request's data, across the three attempts so far.
	r = e.Call(t, cust, "POST", "/v1/kyc/verifications", "fail-key-003", kycBody(panA))
	if r.Status != 201 || r.Str("status") != "verified" {
		t.Fatalf("third try: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM customer_consents`); n != 1 {
		t.Fatalf("%d consents", n)
	}
	if st := e.Call(t, cust, "GET", "/v1/kyc", "", nil); st.Str("tier") != "full" {
		t.Fatalf("tier: %v", st.Body)
	}
}

func TestKYCInputRules(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	cust := e.unverified(t, "9876510008")
	for name, body := range map[string]map[string]any{
		"bad pan":      {"pan": "abcde1234f", "terms_version": termsV, "consent": true},
		"short pan":    {"pan": "ABCDE1234", "terms_version": termsV, "consent": true},
		"no consent":   {"pan": panA, "terms_version": termsV, "consent": false},
		"unknown":      {"pan": panA, "terms_version": "1999", "consent": true},
		"missing both": {"pan": panA},
	} {
		if r := e.Call(t, cust, "POST", "/v1/kyc/verifications", Key("k"), body); r.Status != 400 {
			t.Errorf("%s: %d %v", name, r.Status, r.Body)
		}
	}
	if e.KYCFake.Calls() != 0 || e.Count(t, `SELECT count(*) FROM kyc_verifications`) != 0 || e.Count(t, `SELECT count(*) FROM customer_consents`) != 0 {
		t.Fatal("a refused request left something behind")
	}
	staff := e.Staff(t, e.A, "s@a.test", "owner")
	if r := e.Call(t, staff, "GET", "/v1/kyc", "", nil); r.Status != 403 {
		t.Errorf("staff: %d", r.Status)
	}
	if r := e.Call(t, Session{Tenant: e.A}, "GET", "/v1/kyc", "", nil); r.Status != 401 {
		t.Errorf("anonymous: %d", r.Status)
	}
}

func TestKYCOnePendingAndStaleExpiry(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	cust := e.unverified(t, "9876510009")
	e.Clock.Set(time.Now().UTC().Truncate(time.Second))
	// An attempt that was started and never completed.
	if _, err := e.DB.Admin.Exec(context.Background(), `
		INSERT INTO terms_versions (version, body_url, published_at) VALUES ('old', 'x', now() - interval '1 day') ON CONFLICT DO NOTHING`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.DB.Admin.Exec(context.Background(), `
		WITH c AS (INSERT INTO customer_consents (tenant_id, customer_id, terms_version_id, ip)
		           SELECT cu.tenant_id, cu.id, (SELECT id FROM terms_versions WHERE version = 'old'), '10.0.0.9'
		           FROM customers cu WHERE cu.uuid = $1::uuid RETURNING id, tenant_id, customer_id)
		INSERT INTO kyc_verifications (tenant_id, customer_id, consent_id, provider, pan_masked, idempotency_key, created_at, updated_at)
		SELECT tenant_id, customer_id, id, 'fake', 'XXXXXX234F', 'stuck-key-1', $2, $2 FROM c`, cust.UUID, e.Clock.Now()); err != nil {
		t.Fatal(err)
	}
	if r := e.Call(t, cust, "POST", "/v1/kyc/verifications", "fresh-key-01", kycBody(panA)); r.Status != 409 || r.ErrCode() != "in_progress" {
		t.Fatalf("while pending: %d %v", r.Status, r.Body)
	}
	e.Clock.Advance(10 * time.Minute)
	if r := e.Call(t, cust, "POST", "/v1/kyc/verifications", "fresh-key-02", kycBody(panA)); r.Status != 201 || r.Str("status") != "verified" {
		t.Fatalf("after expiry: %d %v", r.Status, r.Body)
	}
	var code string
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'kyc_failed' AND detail->>'failure_code' = 'timeout'`); n != 1 {
		t.Fatalf("%d audit rows for the expired attempt", n)
	}
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT failure_code FROM kyc_verifications WHERE idempotency_key = 'stuck-key-1'`).Scan(&code); err != nil || code != "timeout" {
		t.Fatalf("stuck attempt: %v %q", err, code)
	}
}

func TestKYCTenantIsolation(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	a := e.unverified(t, "9876510010")
	b := e.Customer(t, e.B, "9876510010") // same phone, other tenant: another customer
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE customers SET kyc_tier = 'none', kyc_provider = NULL, kyc_verified_at = NULL, first_name = 'Asha' WHERE uuid = $1::uuid`, b.UUID); err != nil {
		t.Fatal(err)
	}
	ra := e.Call(t, a, "POST", "/v1/kyc/verifications", "iso-key-0001", kycBody(panA))
	if ra.Status != 201 {
		t.Fatalf("%d %v", ra.Status, ra.Body)
	}
	// Tenant B sees nothing of tenant A, by uuid or by status, and the same key is free there.
	if r := e.Call(t, b, "GET", "/v1/kyc/verifications/"+ra.Str("uuid"), "", nil); r.Status != 404 {
		t.Fatalf("cross tenant read: %d %v", r.Status, r.Body)
	}
	if st := e.Call(t, b, "GET", "/v1/kyc", "", nil); st.Str("tier") != "none" || st.Body["latest"] != nil {
		t.Fatalf("tenant B status: %v", st.Body)
	}
	if r := e.CallTenant(t, e.B, a.Token, "GET", "/v1/kyc", "", nil); r.Status != 401 {
		t.Fatalf("tenant A token on tenant B: %d", r.Status)
	}
	rb := e.Call(t, b, "POST", "/v1/kyc/verifications", "iso-key-0001", kycBody(panB))
	if rb.Status != 201 || rb.Str("uuid") == ra.Str("uuid") {
		t.Fatalf("tenant B same key: %d %v", rb.Status, rb.Body)
	}
	// Another customer of the same tenant cannot read it either.
	c := e.unverified(t, "9876510011")
	if r := e.Call(t, c, "GET", "/v1/kyc/verifications/"+ra.Str("uuid"), "", nil); r.Status != 404 {
		t.Fatalf("other customer read: %d %v", r.Status, r.Body)
	}
	// Row level security: a tenant transaction sees only its own attempts.
	var n int
	err := e.DB.App.WithTenantTx(e.Ctx(e.B), func(ctx context.Context, tx pgxTx) error {
		return tx.QueryRow(ctx, `SELECT count(*) FROM kyc_verifications`).Scan(&n)
	})
	if err != nil || n != 1 {
		t.Fatalf("tenant B sees %d attempts: %v", n, err)
	}
}
