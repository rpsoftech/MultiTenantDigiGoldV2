package kyc

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestMaskPAN(t *testing.T) {
	if got := MaskPAN("ABCDE1234F"); got != "XXXXXX234F" {
		t.Fatalf("got %q", got)
	}
	for _, bad := range []string{"", "abcde1234f", "ABCDE1234", "ABCDE12345", "ABCDE1234FG", "1234567890", "ABCDE 234F"} {
		if MaskPAN(bad) != "" || ValidPAN(bad) {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestVerifyRequestHidesPAN(t *testing.T) {
	r := VerifyRequest{Key: "k", PAN: "ABCDE1234F"}
	var sb strings.Builder
	l := slog.New(slog.NewTextHandler(&sb, nil))
	l.Info("x", "req", r)
	for _, s := range []string{fmt.Sprint(r), fmt.Sprintf("%v", r), fmt.Sprintf("%+v", r), fmt.Sprintf("%#v", r), fmt.Sprintf("%s", r), sb.String()} {
		if strings.Contains(s, "ABCDE1234F") {
			t.Errorf("PAN printed: %s", s)
		}
	}
}

func TestRegistry(t *testing.T) {
	reg := NewRegistry()
	if err := reg.Register(&Fake{}); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(&Fake{}); err == nil {
		t.Error("duplicate accepted")
	}
	if err := reg.Register(&Fake{ProviderName: "Bad Name"}); err == nil {
		t.Error("bad name accepted")
	}
	if _, err := reg.Get("nope"); err == nil {
		t.Error("unknown provider found")
	}
	if v, err := reg.Get("fake"); err != nil || v.Name() != "fake" {
		t.Errorf("get: %v", err)
	}
	if n := reg.Names(); len(n) != 1 || n[0] != "fake" {
		t.Errorf("names %v", n)
	}
}

func TestResultHidesTheHolderName(t *testing.T) {
	r := Result{Verdict: Verified, ProviderRef: "ref", HolderName: "Zubeida Contractor"}
	var sb strings.Builder
	slog.New(slog.NewTextHandler(&sb, nil)).Info("x", "res", r)
	q := VerifyRequest{Key: "k", PAN: "ABCDE1234F", CustomerName: "Zubeida Contractor"}
	for _, s := range []string{fmt.Sprint(r), fmt.Sprintf("%+v", r), fmt.Sprintf("%#v", r), sb.String(), fmt.Sprintf("%+v", q), fmt.Sprintf("%#v", q)} {
		if strings.Contains(s, "Zubeida") {
			t.Errorf("name printed: %s", s)
		}
	}
}

func TestCleanCode(t *testing.T) {
	if cleanCode("invalid_pan") != "invalid_pan" || cleanCode("Name Mismatch for ABCDE1234F") != "verification_failed" || cleanCode("") != "verification_failed" {
		t.Error("cleanCode")
	}
}

func TestFakeAnswersOncePerKey(t *testing.T) {
	f := &Fake{}
	a, _ := f.VerifyPAN(context.Background(), VerifyRequest{Key: "1", PAN: "ABCDE1234F"})
	b, _ := f.VerifyPAN(context.Background(), VerifyRequest{Key: "1", PAN: "ABCDE1234F"})
	if a != b || a.ProviderRef == "" || a.Verdict != Verified {
		t.Fatalf("%+v %+v", a, b)
	}
}

func setuServer(t *testing.T, status int, body string, seen *http.Header) *Setu {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			*seen = r.Header.Clone()
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	s, err := NewSetu(SetuConfig{BaseURL: srv.URL + "/", ClientID: "cid", ClientSecret: "csecret", ProductInstanceID: "pid"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSetuVerdicts(t *testing.T) {
	const pan = "ABCDE1234F"
	var hdr http.Header
	// The documented 200 answer for a valid PAN (https://docs.setu.co/api/data/pan).
	ok := setuServer(t, 200, `{"data":{"aadhaar_seeding_status":"LINKED","category":"Individual","full_name":"John Doe"},`+
		`"message":"PAN is valid","verification":"SUCCESS","traceId":"trace-1"}`, &hdr)
	res, err := ok.VerifyPAN(context.Background(), VerifyRequest{Key: "k", PAN: pan})
	if err != nil || res.Verdict != Verified || res.ProviderRef != "trace-1" || res.HolderName != "John Doe" {
		t.Fatalf("valid: ref=%q holder=%q verdict=%q %v", res.ProviderRef, res.HolderName, res.Verdict, err)
	}
	// The quickstart page writes the verdict in lower case.
	lower := setuServer(t, 200, `{"data":{"full_name":"John Doe"},"verification":"success","traceId":"trace-2"}`, nil)
	if res, err := lower.VerifyPAN(context.Background(), VerifyRequest{Key: "k", PAN: pan}); err != nil || res.Verdict != Verified {
		t.Fatalf("lower case: %v %v", res, err)
	}
	// No name in the answer is passed on as no name: the service then verifies nobody.
	nameless := setuServer(t, 200, `{"data":{"category":"Individual"},"verification":"SUCCESS","traceId":"trace-3"}`, nil)
	if res, err := nameless.VerifyPAN(context.Background(), VerifyRequest{Key: "k", PAN: pan}); err != nil || res.HolderName != "" {
		t.Fatalf("nameless: %v %v", res, err)
	}
	if hdr.Get("x-client-id") != "cid" || hdr.Get("x-client-secret") != "csecret" || hdr.Get("x-product-instance-id") != "pid" {
		t.Errorf("credentials not sent: %v", hdr)
	}
	cases := map[string]struct {
		status  int
		body    string
		verdict Verdict
		wantErr bool
	}{
		"invalid pan":   {200, `{"verification":"failed","message":"PAN is invalid"}`, Rejected, false},
		"other verdict": {200, `{"verification":"pending","traceId":"t"}`, "", true},
		"no verdict":    {200, `{"success":true,"data":{"status":"VALID"},"traceId":"t"}`, "", true},
		"unprocessable": {422, `{"error":"invalid pan ` + pan + `"}`, Rejected, false},
		"bad request":   {400, `{"error":"invalid pan ` + pan + `"}`, "", true},
		"not found":     {404, `{}`, "", true},
		"method":        {405, `{}`, "", true},
		"media type":    {415, `{}`, "", true},
		"unauthorised":  {401, `{"error":"bad secret csecret ` + pan + `"}`, "", true},
		"rate limited":  {429, `{}`, "", true},
		"server error":  {503, `<html>` + pan + `</html>`, "", true},
		"garbage":       {200, `not json ` + pan, "", true},
		"no trace id":   {200, `{"verification":"SUCCESS","data":{"full_name":"John Doe"}}`, "", true},
	}
	for name, c := range cases {
		s := setuServer(t, c.status, c.body, nil)
		res, err := s.VerifyPAN(context.Background(), VerifyRequest{Key: "k", PAN: pan})
		if c.wantErr {
			if err == nil {
				t.Errorf("%s: no error", name)
			} else if strings.Contains(err.Error(), pan) || strings.Contains(err.Error(), "csecret") {
				t.Errorf("%s: error leaks: %v", name, err)
			}
			continue
		}
		if err != nil || res.Verdict != c.verdict || res.FailureCode != "invalid_pan" {
			t.Errorf("%s: %+v %v", name, res, err)
		}
	}
}

func TestSetuUnreachableAndConfig(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	s, _ := NewSetu(SetuConfig{BaseURL: url, ClientID: "a", ClientSecret: "b", ProductInstanceID: "c"})
	if _, err := s.VerifyPAN(context.Background(), VerifyRequest{PAN: "ABCDE1234F"}); err == nil || strings.Contains(err.Error(), "ABCDE1234F") {
		t.Errorf("unreachable: %v", err)
	}
	if _, err := NewSetu(SetuConfig{BaseURL: "x"}); err == nil {
		t.Error("incomplete config accepted")
	}
	if s.Name() != "setu" {
		t.Error("name")
	}
}
