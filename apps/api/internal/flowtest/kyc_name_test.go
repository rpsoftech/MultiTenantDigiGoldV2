package flowtest

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/kyc"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

// named gives a customer a profile name directly, whatever their KYC state.
func (e *Env) named(t *testing.T, s Session, first, last string) {
	t.Helper()
	if _, err := e.DB.Admin.Exec(context.Background(),
		`UPDATE customers SET first_name = NULLIF($2, ''), last_name = NULLIF($3, '') WHERE uuid = $1::uuid`, s.UUID, first, last); err != nil {
		t.Fatal(err)
	}
}

func (e *Env) verify(t *testing.T, s Session, pan string) Resp {
	t.Helper()
	return e.Call(t, s, "POST", "/v1/kyc/verifications", Key("kyc"), kycBody(pan))
}

func (e *Env) tier(t *testing.T, s Session) string {
	t.Helper()
	return e.Call(t, s, "GET", "/v1/kyc", "", nil).Str("tier")
}

func holder(name string) func(kyc.VerifyRequest, int) (kyc.Result, error) {
	return func(kyc.VerifyRequest, int) (kyc.Result, error) {
		return kyc.Result{Verdict: kyc.Verified, HolderName: name}, nil
	}
}

func TestKYCAnotherPersonsPANDoesNotRaiseTheTier(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	var buf bytes.Buffer
	e.KYC.Log = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	cust := e.unverified(t, "9876510101")
	e.KYCFake.Script = holder("Zubeida Contractor")

	r := e.verify(t, cust, panA)
	if r.Status != 201 || r.Str("status") != "failed" || r.Str("failure_code") != "name_mismatch" {
		t.Fatalf("mismatch: %d %v", r.Status, r.Body)
	}
	if got := e.tier(t, cust); got != "none" {
		t.Fatalf("tier after a mismatch: %q", got)
	}
	if kinds := e.messageKinds(); len(kinds) != 1 || kinds[0] != notify.KindKYCRejected {
		t.Fatalf("messages: %v", kinds)
	}
	if n := e.Count(t, `SELECT count(*) FROM audit_logs WHERE action = 'kyc_failed' AND detail->>'failure_code' = 'name_mismatch'`); n != 1 {
		t.Fatalf("%d audit rows", n)
	}
	e.Events.Settle(t)
	// The holder's name is compared and dropped.
	all := e.textOfEverything(t) + buf.String() + fmt.Sprint(e.Notify.Messages) + fmt.Sprint(r.Body) +
		fmt.Sprint(e.Call(t, cust, "GET", "/v1/kyc", "", nil).Body)
	for _, secret := range []string{"Zubeida", "Contractor"} {
		if strings.Contains(strings.ToLower(all), strings.ToLower(secret)) {
			t.Errorf("the holder's name %q was kept or shown", secret)
		}
	}
}

func TestKYCNameInAnotherCaseOrOrderAndWithInitialsVerifies(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	cust := e.unverified(t, "9876510102")
	e.named(t, cust, "r.", "PATIL")
	e.KYCFake.Script = holder("Patil  Rajesh Kumar")
	if r := e.verify(t, cust, panA); r.Status != 201 || r.Str("status") != "verified" || e.tier(t, cust) != "full" {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
}

func TestKYCAsksForAProfileNameFirst(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	cust := e.unverified(t, "9876510103")
	e.named(t, cust, "", "")
	if r := e.verify(t, cust, panA); r.Status != 409 || r.ErrCode() != "profile_incomplete" {
		t.Fatalf("no name: %d %v", r.Status, r.Body)
	}
	if e.KYCFake.Calls() != 0 || e.Count(t, `SELECT count(*) FROM kyc_verifications`) != 0 || e.Count(t, `SELECT count(*) FROM customer_consents`) != 0 {
		t.Fatal("a refused request left something behind")
	}
}

// An answer that names nobody verifies nobody, and says nothing about the customer.
func TestKYCAnswerWithoutAHolderNameVerifiesNobody(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	cust := e.unverified(t, "9876510104")
	e.KYCFake.Nameless = true
	r := e.verify(t, cust, panA)
	if r.Status != 201 || r.Str("status") != "failed" || r.Str("failure_code") != "bad_provider_answer" || e.tier(t, cust) != "none" {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
}

// The name that is verified is the one on the profile when the verdict is recorded: changing it while the provider is
// asked does not slip another name past the check.
func TestKYCNameChangedDuringTheCheck(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	cust := e.unverified(t, "9876510105")
	e.KYCFake.Script = func(req kyc.VerifyRequest, _ int) (kyc.Result, error) {
		if r := e.Call(t, cust, "PUT", "/v1/profile", "", map[string]any{"first_name": "Ravi", "last_name": "Kumar"}); r.Status != 200 {
			return kyc.Result{}, fmt.Errorf("profile: %d %v", r.Status, r.Body)
		}
		return kyc.Result{Verdict: kyc.Verified, HolderName: req.CustomerName}, nil
	}
	if r := e.verify(t, cust, panA); r.Str("failure_code") != "name_mismatch" || e.tier(t, cust) != "none" {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
}

// Nobody gets to try name after name against a PAN that is not theirs.
func TestKYCRefusedAttemptsAreLimited(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	e.Clock.Set(time.Now().UTC().Truncate(time.Second))
	cust := e.unverified(t, "9876510106")
	e.KYCFake.Script = holder("Zubeida Contractor")

	first := e.Call(t, cust, "POST", "/v1/kyc/verifications", "limit-key-0", kycBody(panA))
	for i := 1; i < kyc.MaxRefusedAttempts; i++ {
		if r := e.verify(t, cust, panA); r.Str("failure_code") != "name_mismatch" {
			t.Fatalf("attempt %d: %d %v", i, r.Status, r.Body)
		}
	}
	if r := e.verify(t, cust, panA); r.Status != 429 || r.ErrCode() != "too_many_attempts" {
		t.Fatalf("over the limit: %d %v", r.Status, r.Body)
	}
	if e.KYCFake.Calls() != kyc.MaxRefusedAttempts {
		t.Fatalf("provider asked %d times", e.KYCFake.Calls())
	}
	// A repeat of an earlier call is still answered.
	if r := e.Call(t, cust, "POST", "/v1/kyc/verifications", "limit-key-0", kycBody(panA)); r.Status != 200 || r.Str("uuid") != first.Str("uuid") {
		t.Fatalf("replay: %d %v", r.Status, r.Body)
	}
	// A day later the refusals no longer count. The rows are aged; moving the clock would end the session too.
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE kyc_verifications SET created_at = created_at - interval '25 hours'`); err != nil {
		t.Fatal(err)
	}
	e.KYCFake.Script = nil
	if r := e.verify(t, cust, panA); r.Status != 201 || r.Str("status") != "verified" {
		t.Fatalf("next day: %d %v", r.Status, r.Body)
	}
}

func TestKYCVerifiedNameCannotBeChanged(t *testing.T) {
	e := New(t)
	e.seedTerms(t, termsV)
	cust := e.unverified(t, "9876510107")
	put := func(first, last, address, email string) Resp {
		return e.Call(t, cust, "PUT", "/v1/profile", "", map[string]any{"first_name": first, "last_name": last, "address": address, "email": email})
	}
	if r := put("Asha", "Patel", "", ""); r.Status != 200 {
		t.Fatalf("before KYC: %d %v", r.Status, r.Body)
	}
	if r := e.verify(t, cust, panA); r.Str("status") != "verified" {
		t.Fatalf("%d %v", r.Status, r.Body)
	}
	for _, c := range [][2]string{{"Usha", "Patel"}, {"Asha", "Shah"}, {"Asha", ""}, {"asha", "Patel"}} {
		if r := put(c[0], c[1], "", ""); r.Status != 409 || r.ErrCode() != "name_locked" {
			t.Errorf("name %v: %d %v", c, r.Status, r.Body)
		}
	}
	if r := put(" Asha ", "Patel", "1 New Road", "asha@example.com"); r.Status != 200 || r.Str("address") != "1 New Road" || r.Str("email") != "asha@example.com" {
		t.Fatalf("address and email: %d %v", r.Status, r.Body)
	}
	if n := e.Count(t, `SELECT count(*) FROM customers WHERE uuid = $1::uuid AND first_name = 'Asha' AND last_name = 'Patel'`, cust.UUID); n != 1 {
		t.Error("the verified name changed")
	}
	// A customer verified before names were checked, with none on file, can still give one, once.
	old := e.Customer(t, e.A, "9876510108")
	if r := e.Call(t, old, "PUT", "/v1/profile", "", map[string]any{"first_name": "Old"}); r.Status != 200 {
		t.Fatalf("first name of an older customer: %d %v", r.Status, r.Body)
	}
	if r := e.Call(t, old, "PUT", "/v1/profile", "", map[string]any{"first_name": "Other"}); r.Status != 409 {
		t.Fatalf("second name: %d %v", r.Status, r.Body)
	}
}
