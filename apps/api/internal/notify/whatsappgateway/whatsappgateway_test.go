package whatsappgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

var tokenSeq atomic.Int64

// newToken gives each test its own token, so the shared limiter and health state of one test never leak into another.
func newToken() string { return fmt.Sprintf("gw-secret-token-%d", tokenSeq.Add(1)) }

type rig struct {
	p     *Provider
	token string
	logs  *bytes.Buffer
	calls atomic.Int64
}

func newRig(t *testing.T, h http.HandlerFunc, mod ...func(*Config)) *rig {
	t.Helper()
	r := &rig{token: newToken(), logs: &bytes.Buffer{}}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.calls.Add(1)
		h(w, req)
	}))
	t.Cleanup(srv.Close)
	cfg := Config{BaseURL: srv.URL + "/", Token: r.token, RetryBackoff: time.Millisecond, Timeout: 2 * time.Second,
		Log: slog.New(slog.NewTextHandler(r.logs, nil))}
	for _, m := range mod {
		m(&cfg)
	}
	p, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	r.p = p
	return r
}

func msg(phone string) notify.Message {
	return notify.Message{ID: "n1", Kind: notify.KindOTPLogin, To: notify.Recipient{Phone: phone},
		Content: notify.Content{Text: "482913 is your login code."}}
}

func answer(body string) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) { _, _ = fmt.Fprint(w, body) }
}

func TestSendPostsTheTextToOneNumberWithTheTokenAndNoHeadlessHeader(t *testing.T) {
	var got struct {
		To  []string `json:"to"`
		Msg string   `json:"msg"`
	}
	var hdr http.Header
	var method, path string
	r := newRig(t, func(w http.ResponseWriter, req *http.Request) {
		hdr, method, path = req.Header.Clone(), req.Method, req.URL.Path
		_ = json.NewDecoder(req.Body).Decode(&got)
		_, _ = fmt.Fprint(w, `{"919876543210": true}`)
	})
	id, err := r.p.Send(context.Background(), msg("9876543210"))
	if err != nil || id != "" {
		t.Fatalf("id %q err %v", id, err)
	}
	if method != http.MethodPost || path != "/send_message" {
		t.Errorf("%s %s", method, path)
	}
	if hdr.Get("X-Api-Token") != r.token || hdr.Get("Content-Type") != "application/json" {
		t.Errorf("headers %v", hdr)
	}
	if _, has := hdr["Headless"]; has {
		t.Error("headless header must not be sent")
	}
	if len(got.To) != 1 || got.To[0] != "919876543210" || got.Msg != "482913 is your login code." {
		t.Errorf("body %+v", got)
	}
	if r.p.Name() != "whatsapp_gateway" || r.p.Channel() != notify.ChannelWhatsApp {
		t.Error("identity")
	}
}

func TestAFalseResultIsAPermanentFailureAndIsNotRetried(t *testing.T) {
	for name, body := range map[string]string{
		"keyed":   `{"919876543210": false}`,
		"mixed":   `{"919876543210":false,"912340000002":true}`,
		"empty":   `{}`,
		"list":    `[{"number":"919876543210","status":false}]`,
		"unknown": `{"hello":"world"}`,
		"junk":    `not json`,
		"missing": `{"911111111111": true}`,
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, answer(body))
			_, err := r.p.Send(context.Background(), msg("9876543210"))
			if !errors.Is(err, notify.ErrPermanent) {
				t.Fatalf("want permanent, got %v", err)
			}
			if r.calls.Load() != 1 {
				t.Errorf("calls %d, a false result must not be retried", r.calls.Load())
			}
		})
	}
}

func TestResponseShape(t *testing.T) {
	const n = "919876543210"
	cases := []struct {
		body     string
		sent, ok bool
	}{
		{`{"919876543210": true}`, true, true},
		{`{"919876543210": false}`, false, true},
		// The confirmed sample: mixed results, ours is one of them.
		{`{"919876543210":true,"912340000002":false}`, true, true},
		{`{"919420000001":true,"919876543210":false}`, false, true},
		// Fail closed.
		{`{"911111111111": true}`, false, false}, // key not in the request
		{`{}`, false, false},
		{``, false, false},
		{`not json`, false, false},
		{`true`, false, false},
		{`[true]`, false, false},
		{`[{"number": "919876543210", "status": true}]`, false, false},
		{`{"result": {"919876543210": true}}`, false, false},
		{`{"919876543210": "true"}`, false, false},
		{`{"919876543210": 1}`, false, false},
		{`{"919876543210": null}`, false, false},
		{`{"919876543210": flase}`, false, false},
		{`null`, false, false},
	}
	for _, c := range cases {
		sent, err := parseResult([]byte(c.body), n)
		if sent != c.sent || (err == nil) != c.ok {
			t.Errorf("%s: sent=%v err=%v, want sent=%v ok=%v", c.body, sent, err, c.sent, c.ok)
		}
	}
}

func TestUnauthorizedAndForbiddenMarkTheProviderUnavailableAndAlert(t *testing.T) {
	for _, code := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			r := newRig(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(code) })
			_, err := r.p.Send(context.Background(), msg("9876543210"))
			if !errors.Is(err, notify.ErrProviderUnavailable) || errors.Is(err, notify.ErrPermanent) {
				t.Fatalf("want unavailable and not permanent, got %v", err)
			}
			if r.p.Healthy() {
				t.Error("provider must be unhealthy")
			}
			if r.calls.Load() != 1 {
				t.Errorf("calls %d: 401 and 403 are not retried", r.calls.Load())
			}
			if !strings.Contains(r.logs.String(), "ALERT") || !strings.Contains(r.logs.String(), "not logged in") {
				t.Errorf("no alert line: %q", r.logs.String())
			}
			// Further messages fail over at once, without a request, until the probe time.
			_, err = r.p.Send(context.Background(), msg("9876543210"))
			if !errors.Is(err, notify.ErrProviderUnavailable) || r.calls.Load() != 1 {
				t.Errorf("second send: err %v calls %d", err, r.calls.Load())
			}
		})
	}
}

func TestAProbeAfterTheCooldownBringsTheProviderBack(t *testing.T) {
	var loggedOut atomic.Bool
	loggedOut.Store(true)
	r := newRig(t, func(w http.ResponseWriter, _ *http.Request) {
		if loggedOut.Load() {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_, _ = fmt.Fprint(w, `{"919876543210": true}`)
	}, func(c *Config) { c.ProbeAfter = 30 * time.Millisecond })
	if _, err := r.p.Send(context.Background(), msg("9876543210")); !errors.Is(err, notify.ErrProviderUnavailable) {
		t.Fatal(err)
	}
	loggedOut.Store(false)
	time.Sleep(60 * time.Millisecond)
	if _, err := r.p.Send(context.Background(), msg("9876543210")); err != nil {
		t.Fatalf("probe: %v", err)
	}
	if !r.p.Healthy() {
		t.Error("provider must be healthy again")
	}
}

func TestServerErrorsAreRetriedAFewTimesThenReturnedAsRetryable(t *testing.T) {
	r := newRig(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	_, err := r.p.Send(context.Background(), msg("9876543210"))
	if err == nil || errors.Is(err, notify.ErrPermanent) || errors.Is(err, notify.ErrProviderUnavailable) {
		t.Fatalf("want a plain retryable error, got %v", err)
	}
	if r.calls.Load() != 3 {
		t.Errorf("calls %d, want 3", r.calls.Load())
	}
	if !r.p.Healthy() {
		t.Error("a 5xx is not a logged out session")
	}
}

func TestServerErrorThenSuccess(t *testing.T) {
	var n atomic.Int64
	r := newRig(t, func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		_, _ = fmt.Fprint(w, `{"919876543210": true}`)
	})
	if _, err := r.p.Send(context.Background(), msg("9876543210")); err != nil || r.calls.Load() != 2 {
		t.Fatalf("err %v calls %d", err, r.calls.Load())
	}
}

func TestOtherClientErrorsArePermanentAndNotRetried(t *testing.T) {
	r := newRig(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadRequest) })
	_, err := r.p.Send(context.Background(), msg("9876543210"))
	if !errors.Is(err, notify.ErrPermanent) || r.calls.Load() != 1 {
		t.Fatalf("err %v calls %d", err, r.calls.Load())
	}
	r = newRig(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusTooManyRequests) })
	_, err = r.p.Send(context.Background(), msg("9876543210"))
	if err == nil || errors.Is(err, notify.ErrPermanent) || r.calls.Load() != 1 {
		t.Fatalf("429: err %v calls %d", err, r.calls.Load())
	}
}

func TestATimeoutIsRetriedAndThenRetryable(t *testing.T) {
	release := make(chan struct{})
	r := newRig(t, func(w http.ResponseWriter, req *http.Request) {
		select {
		case <-release:
		case <-req.Context().Done():
		}
	}, func(c *Config) { c.HTTP = &http.Client{Timeout: 40 * time.Millisecond}; c.MaxAttempts = 2 })
	t.Cleanup(func() { close(release) })
	start := time.Now()
	_, err := r.p.Send(context.Background(), msg("9876543210"))
	if err == nil || errors.Is(err, notify.ErrPermanent) || errors.Is(err, notify.ErrProviderUnavailable) {
		t.Fatalf("want retryable, got %v", err)
	}
	if r.calls.Load() != 2 || time.Since(start) > 3*time.Second {
		t.Errorf("calls %d after %v", r.calls.Load(), time.Since(start))
	}
	if strings.Contains(err.Error(), r.token) {
		t.Error("token in error")
	}
}

func TestACancelledContextStopsTheSend(t *testing.T) {
	r := newRig(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) },
		func(c *Config) { c.RetryBackoff = time.Hour })
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := r.p.Send(ctx, msg("9876543210")); err == nil || time.Since(start) > 2*time.Second {
		t.Fatalf("err %v after %v", err, time.Since(start))
	}
}

func TestSendersWithTheSameTokenShareTheRateLimit(t *testing.T) {
	const senders, each = 4, 4 // 16 requests need at least 5 windows of one second: the first 3 at once
	var mu sync.Mutex
	var times []time.Time
	r := newRig(t, func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		times = append(times, time.Now())
		mu.Unlock()
		_, _ = fmt.Fprint(w, `{"919876543210": true}`)
	})
	// Four providers, as four tenants with the same default token would have.
	var ps []*Provider
	for i := 0; i < senders; i++ {
		cfg := r.p.cfg
		p, err := New(cfg)
		if err != nil {
			t.Fatal(err)
		}
		ps = append(ps, p)
	}
	var wg sync.WaitGroup
	for _, p := range ps {
		for i := 0; i < each; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if _, err := p.Send(context.Background(), msg("9876543210")); err != nil {
					t.Error(err)
				}
			}()
		}
	}
	wg.Wait()
	sort.Slice(times, func(i, j int) bool { return times[i].Before(times[j]) })
	if len(times) != senders*each {
		t.Fatalf("%d requests", len(times))
	}
	// No window of one second may hold more than 3 requests: the 4th request after any request is a full second later.
	// Timestamps are taken by the server after the network hop, so allow a little jitter.
	for i := 3; i < len(times); i++ {
		if d := times[i].Sub(times[i-3]); d < 950*time.Millisecond {
			t.Fatalf("requests %d and %d are only %v apart: more than 3 in one second", i-3, i, d)
		}
	}
}

func TestDifferentTokensDoNotShareALimit(t *testing.T) {
	var n atomic.Int64
	h := func(w http.ResponseWriter, _ *http.Request) { n.Add(1); _, _ = fmt.Fprint(w, `{"919876543210": true}`) }
	a, b := newRig(t, h), newRig(t, h)
	start := time.Now()
	for i := 0; i < 3; i++ {
		if _, err := a.p.Send(context.Background(), msg("9876543210")); err != nil {
			t.Fatal(err)
		}
		if _, err := b.p.Send(context.Background(), msg("9876543210")); err != nil {
			t.Fatal(err)
		}
	}
	if time.Since(start) > 800*time.Millisecond {
		t.Errorf("6 requests on two tokens took %v", time.Since(start))
	}
}

func TestPhoneFormatting(t *testing.T) {
	good := map[string]string{
		"9876543210":       "919876543210",
		"98765 43210":      "919876543210",
		"+91 98765-43210":  "919876543210",
		"919876543210":     "919876543210",
		"09876543210":      "919876543210",
		"(98765) 43210":    "919876543210",
		"+14155550123":     "14155550123",
		"  +91.9876543210": "919876543210",
	}
	for in, want := range good {
		if got, err := FormatNumber(in, "91"); err != nil || got != want {
			t.Errorf("%q: %q %v, want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "12345", "98765432", "abcdefghij", "98765x3210", "++919876543210", "0919876543210123", "0091987654321",
		"9876543210123456", "+0123456789012", "91987654321@c.us", "9876543210\n9876543211"} {
		if got, err := FormatNumber(bad, "91"); err == nil {
			t.Errorf("%q must be rejected, got %q", bad, got)
		}
	}
}

func TestAMalformedNumberOrEmptyTextIsPermanentAndSendsNothing(t *testing.T) {
	r := newRig(t, answer(`{"919876543210": true}`))
	if _, err := r.p.Send(context.Background(), msg("12345")); !errors.Is(err, notify.ErrPermanent) {
		t.Errorf("number: %v", err)
	}
	m := msg("9876543210")
	m.Text = "  "
	if _, err := r.p.Send(context.Background(), m); !errors.Is(err, notify.ErrPermanent) {
		t.Errorf("text: %v", err)
	}
	if r.calls.Load() != 0 {
		t.Errorf("calls %d", r.calls.Load())
	}
}

func TestTheTokenTheNumberAndTheCodeNeverReachTheLogsOrErrors(t *testing.T) {
	var out []string
	for _, code := range []int{http.StatusUnauthorized, http.StatusBadGateway, http.StatusOK} {
		r := newRig(t, func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(code)
			_, _ = fmt.Fprint(w, `{"919876543210": false}`)
		})
		_, err := r.p.Send(context.Background(), msg("9876543210"))
		out = append(out, r.logs.String())
		if err != nil {
			out = append(out, err.Error())
		}
		out = append(out, r.token)
		for _, s := range out[:len(out)-1] {
			for _, secret := range []string{r.token, "9876543210", "919876543210", "482913"} {
				if strings.Contains(s, secret) {
					t.Errorf("status %d: %q leaks %q", code, s, secret)
				}
			}
		}
		out = out[:0]
	}
}

func TestATransportErrorNeverCarriesTheToken(t *testing.T) {
	r := newRig(t, answer(`{"919876543210": true}`), func(c *Config) { c.BaseURL = "http://127.0.0.1:1"; c.MaxAttempts = 1 })
	_, err := r.p.Send(context.Background(), msg("9876543210"))
	if err == nil || strings.Contains(err.Error(), r.token) {
		t.Fatalf("%v", err)
	}
}

func TestNewNeedsItsSettings(t *testing.T) {
	for _, c := range []Config{{}, {BaseURL: "http://x"}, {Token: "t"}} {
		if _, err := New(c); err == nil {
			t.Errorf("%+v must be refused", c)
		}
	}
}
