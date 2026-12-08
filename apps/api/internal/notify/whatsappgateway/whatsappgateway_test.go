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
	"net/http/httptrace"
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

// The gateway has no idempotency key, so a request that reached it is never repeated inside Send: the delivery
// layer decides whether to retry later.
func TestAServerErrorIsNotRetriedInsideSendAndIsReturnedAsRetryable(t *testing.T) {
	r := newRig(t, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	_, err := r.p.Send(context.Background(), msg("9876543210"))
	if err == nil || errors.Is(err, notify.ErrPermanent) || errors.Is(err, notify.ErrProviderUnavailable) {
		t.Fatalf("want a plain retryable error, got %v", err)
	}
	if r.calls.Load() != 1 {
		t.Errorf("calls %d, a 5xx after the request was received must not be repeated", r.calls.Load())
	}
	if !r.p.Healthy() {
		t.Error("a 5xx is not a logged out session")
	}
}

// failingTransport fails every request before anything is written, as a refused connection does.
type failingTransport struct{ n atomic.Int64 }

func (f *failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	f.n.Add(1)
	return nil, errors.New("dial tcp: connection refused")
}

func TestAFailureBeforeTheRequestLeavesIsRetriedAndBounded(t *testing.T) {
	ft := &failingTransport{}
	r := newRig(t, answer(`{}`), func(c *Config) { c.HTTP = &http.Client{Transport: ft}; c.MaxAttempts = 3 })
	_, err := r.p.Send(context.Background(), msg("9876543210"))
	if err == nil || errors.Is(err, notify.ErrPermanent) || errors.Is(err, notify.ErrProviderUnavailable) {
		t.Fatalf("want retryable, got %v", err)
	}
	if ft.n.Load() != 3 {
		t.Errorf("tries %d, want 3", ft.n.Load())
	}
}

func TestAConnectionRefusedIsRetriedThenSucceeds(t *testing.T) {
	var n atomic.Int64
	srv := httptest.NewServer(answer(`{"919876543210": true}`))
	t.Cleanup(srv.Close)
	rt := roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if n.Add(1) == 1 {
			return nil, errors.New("dial tcp: connection refused")
		}
		return http.DefaultTransport.RoundTrip(req)
	})
	p, err := New(Config{BaseURL: srv.URL, Token: newToken(), RetryBackoff: time.Millisecond, HTTP: &http.Client{Transport: rt}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Send(context.Background(), msg("9876543210")); err != nil || n.Load() != 2 {
		t.Fatalf("err %v tries %d", err, n.Load())
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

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

func TestATimeoutAfterTheRequestWasSentIsNotRepeated(t *testing.T) {
	release := make(chan struct{})
	r := newRig(t, func(w http.ResponseWriter, req *http.Request) {
		select {
		case <-release:
		case <-req.Context().Done():
		}
	}, func(c *Config) { c.HTTP = &http.Client{Timeout: 40 * time.Millisecond}; c.MaxAttempts = 3 })
	t.Cleanup(func() { close(release) })
	_, err := r.p.Send(context.Background(), msg("9876543210"))
	if err == nil || errors.Is(err, notify.ErrPermanent) || errors.Is(err, notify.ErrProviderUnavailable) {
		t.Fatalf("want retryable, got %v", err)
	}
	if r.calls.Load() != 1 {
		t.Errorf("calls %d: the gateway may have sent it, so Send must not repeat it", r.calls.Load())
	}
	if strings.Contains(err.Error(), r.token) {
		t.Error("token in error")
	}
}

// loggedOutRig is a gateway that is down: it answers 401 once, then whatever mode says.
type loggedOutRig struct {
	*rig
	hits    atomic.Int64
	started chan struct{} // closed-over signal: a request arrived
	hold    chan struct{} // the handler waits on it
}

func newLoggedOut(t *testing.T) *loggedOutRig {
	t.Helper()
	l := &loggedOutRig{started: make(chan struct{}, 10), hold: make(chan struct{})}
	var first atomic.Bool
	l.rig = newRig(t, func(w http.ResponseWriter, req *http.Request) {
		l.hits.Add(1)
		if first.CompareAndSwap(false, true) {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		l.started <- struct{}{}
		select {
		case <-l.hold:
			_, _ = fmt.Fprint(w, `{"919876543210": true}`)
		case <-req.Context().Done():
		}
	}, func(c *Config) { c.ProbeAfter = 20 * time.Millisecond })
	t.Cleanup(func() {
		select {
		case <-l.hold:
		default:
			close(l.hold)
		}
	})
	if _, err := l.p.Send(context.Background(), msg("9876543210")); !errors.Is(err, notify.ErrProviderUnavailable) {
		t.Fatal(err)
	}
	time.Sleep(40 * time.Millisecond) // the probe time has come
	return l
}

func TestACancelledProbeDoesNotBlockLaterProbes(t *testing.T) {
	l := newLoggedOut(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := l.p.Send(ctx, msg("9876543210")); done <- err }()
	<-l.started // the probe is in flight
	cancel()
	if err := <-done; err == nil || errors.Is(err, notify.ErrPermanent) {
		t.Fatalf("cancelled probe: %v", err)
	}
	// The probe was released: after the next probe time another probe goes out, and a good answer brings the provider back.
	close(l.hold)
	time.Sleep(40 * time.Millisecond)
	if _, err := l.p.Send(context.Background(), msg("9876543210")); err != nil {
		t.Fatalf("second probe: %v", err)
	}
	if !l.p.Healthy() {
		t.Error("provider must be healthy again")
	}
}

func TestOnlyOneProbeGoesOutWhileTheSessionIsDown(t *testing.T) {
	l := newLoggedOut(t)
	done := make(chan error, 1)
	go func() { _, err := l.p.Send(context.Background(), msg("9876543210")); done <- err }()
	<-l.started // the one probe is in flight and holds the gate
	var wg sync.WaitGroup
	for i := 0; i < 5; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := l.p.Send(context.Background(), msg("9876543210")); !errors.Is(err, notify.ErrProviderUnavailable) {
				t.Errorf("a second sender must fail over while the probe is out: %v", err)
			}
		}()
	}
	wg.Wait()
	if got := l.hits.Load(); got != 2 { // the first 401 and the one probe
		t.Errorf("requests %d, want 2", got)
	}
	close(l.hold)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestAProbeThatFailsBeforeSendingIsReleasedAndRetriesStayInsideIt(t *testing.T) {
	ft := &failingTransport{}
	r := newRig(t, answer(`{}`), func(c *Config) {
		c.HTTP = &http.Client{Transport: ft}
		c.ProbeAfter = 20 * time.Millisecond
		c.RetryBackoff = 30 * time.Millisecond
	})
	r.p.gate.markDown(20 * time.Millisecond)
	time.Sleep(40 * time.Millisecond)
	done := make(chan error, 1)
	go func() { _, err := r.p.Send(context.Background(), msg("9876543210")); done <- err }()
	time.Sleep(15 * time.Millisecond) // the probe is now sleeping between its tries
	if _, err := r.p.Send(context.Background(), msg("9876543210")); !errors.Is(err, notify.ErrProviderUnavailable) {
		t.Errorf("no second probe while the first one is retrying: %v", err)
	}
	if err := <-done; err == nil {
		t.Fatal("probe must fail")
	}
	if ft.n.Load() != 3 {
		t.Errorf("tries %d", ft.n.Load())
	}
	// Released at the end: a later probe may go out.
	time.Sleep(40 * time.Millisecond)
	if ok, probe := r.p.gate.admit(); !ok || probe == 0 {
		t.Errorf("probe not released: ok=%v probe=%d", ok, probe)
	}
}

func TestACancelledContextStopsTheSend(t *testing.T) {
	ft := &failingTransport{}
	r := newRig(t, answer(`{}`), func(c *Config) { c.RetryBackoff = time.Hour; c.HTTP = &http.Client{Transport: ft} })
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

// lateHookTransport fails the request at once and fires the trace hook afterwards from another goroutine, as the
// real transport does when a request times out while its write is still running.
type lateHookTransport struct{ wg *sync.WaitGroup }

func (l lateHookTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if tr := httptrace.ContextClientTrace(req.Context()); tr != nil && tr.WroteRequest != nil {
		l.wg.Add(1)
		go func() {
			defer l.wg.Done()
			time.Sleep(5 * time.Millisecond)
			tr.WroteRequest(httptrace.WroteRequestInfo{Err: errors.New("write on closed connection")})
		}()
	}
	return nil, errors.New("context deadline exceeded (client timeout)")
}

// The race detector fails this test when the flag the hook sets is a plain bool.
func TestTraceHookFiringAfterTheRequestFailedIsRaceFree(t *testing.T) {
	var hooks, senders sync.WaitGroup
	for i := 0; i < 50; i++ {
		p, err := New(Config{BaseURL: "http://gateway.test", Token: newToken(), MaxAttempts: 1,
			HTTP: &http.Client{Transport: lateHookTransport{&hooks}}})
		if err != nil {
			t.Fatal(err)
		}
		senders.Add(1)
		go func() {
			defer senders.Done()
			if _, err := p.Send(context.Background(), msg("9876543210")); err == nil {
				t.Error("must fail")
			}
		}()
	}
	senders.Wait()
	hooks.Wait()
}

func TestAStaleProbeOwnerCannotEndANewerProbe(t *testing.T) {
	g := &gate{nowFn: time.Now}
	g.markDown(0)
	okA, a := g.admit() // probe A
	if !okA || a == 0 {
		t.Fatalf("probe A: %v %d", okA, a)
	}
	g.markDown(0)        // A's answer was 401: the gate is down again and A's probe is over
	okB, bb := g.admit() // probe B starts
	if !okB || bb == 0 || bb == a {
		t.Fatalf("probe B: %v %d (A was %d)", okB, bb, a)
	}
	g.release(a) // A's deferred release runs late
	if ok, _ := g.admit(); ok {
		t.Fatal("A's release ended B's probe: a second probe was admitted")
	}
	g.release(bb)
	if ok, p := g.admit(); !ok || p == 0 {
		t.Fatalf("B's own release must end its probe: %v %d", ok, p)
	}
	// An ordinary request has no probe to release and must not end one.
	g.release(0)
}
