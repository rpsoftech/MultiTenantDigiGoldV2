// Package whatsappgateway sends WhatsApp text messages through the platform's own gateway: a linked-device session
// that is reached by HTTP. It is a second WhatsApp provider next to whatsappcloud, registered as "whatsapp_gateway".
//
// The gateway has no templates, so the rendered text of the message is sent as it is. It has no delivery callbacks,
// so the provider returns no message id.
//
// Rules that come from the gateway:
//   - every call carries X-Api-Token;
//   - numbers are international digits without a plus sign;
//   - the headless header is never set: the gateway sends before it answers, so the answer is the result;
//   - at most 3 requests per second per token (see gate.go);
//   - 401 and 403 mean the session is not logged in (no QR scan, or the phone unlinked it).
package whatsappgateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptrace"
	"strings"
	"sync/atomic"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

// Name is the registry name and the value stored in notifications.provider.
const Name = "whatsapp_gateway"

// Config holds the gateway settings. They come from the environment, never from the repository.
type Config struct {
	// BaseURL is the gateway root, for example https://gateway.example.com. Tests point it at a local server.
	BaseURL string
	// Token is sent as X-Api-Token. Senders with the same token share one rate limit and one health state.
	Token string
	// CountryCode is put before a ten digit number. Empty means 91.
	CountryCode string
	// Timeout bounds one request. Zero means 10 seconds.
	Timeout time.Duration
	// MaxAttempts bounds the tries of one message. Only a failure before the request left this process is tried
	// again inside Send; a timeout or a 5xx after the gateway got the request is not, because it may have sent the
	// message and the gateway has no idempotency key. Zero means 3.
	MaxAttempts int
	// RetryBackoff is the wait before the second try, doubled for each later one. Zero means 300ms.
	RetryBackoff time.Duration
	// ProbeAfter is how long the provider stays unavailable after a 401 or 403 before one request is let through
	// to see whether the session is back. Zero means 30 seconds.
	ProbeAfter time.Duration
	// Log receives the alert line. Nil means no logging.
	Log *slog.Logger
	// HTTP is the client. Nil means one with Timeout.
	HTTP *http.Client
}

// Provider implements notify.Provider.
type Provider struct {
	cfg  Config
	gate *gate
	log  *slog.Logger
}

// New checks the configuration and returns the provider.
func New(cfg Config) (*Provider, error) {
	if strings.TrimSpace(cfg.BaseURL) == "" || cfg.Token == "" {
		return nil, errors.New("whatsappgateway: base url and token are required")
	}
	cfg.BaseURL = strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if cfg.CountryCode == "" {
		cfg.CountryCode = "91"
	}
	if cfg.Timeout <= 0 {
		cfg.Timeout = 10 * time.Second
	}
	if cfg.MaxAttempts <= 0 {
		cfg.MaxAttempts = 3
	}
	if cfg.RetryBackoff <= 0 {
		cfg.RetryBackoff = 300 * time.Millisecond
	}
	if cfg.ProbeAfter <= 0 {
		cfg.ProbeAfter = 30 * time.Second
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: cfg.Timeout}
	}
	log := cfg.Log
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Provider{cfg: cfg, gate: gateFor(cfg.Token), log: log}, nil
}

// Name is the registry name.
func (p *Provider) Name() string { return Name }

// Channel is WhatsApp.
func (p *Provider) Channel() notify.Channel { return notify.ChannelWhatsApp }

// Healthy is false after a 401 or 403 until a request gets through again.
func (p *Provider) Healthy() bool { return p.gate.healthy() }

// Send sends the rendered text of the message. Nothing about the content or the number is kept in an error.
func (p *Provider) Send(ctx context.Context, m notify.Message) (string, error) {
	to, err := FormatNumber(m.To.Phone, p.cfg.CountryCode)
	if err != nil {
		return "", notify.Permanent(err)
	}
	if strings.TrimSpace(m.Text) == "" {
		return "", notify.Permanent(errors.New("whatsappgateway: message has no text"))
	}
	body, err := json.Marshal(map[string]any{"to": []string{to}, "msg": m.Text})
	if err != nil {
		return "", notify.Permanent(err)
	}
	ok, probe := p.gate.admit()
	if !ok {
		return "", p.unavailable()
	}
	if probe != 0 {
		// The probe is released on every way out that did not settle the session (cancelled context, 5xx,
		// 429, timeout, bad request). markUp and markDown clear it themselves. Never inside the retry loop: that
		// would let a second probe start while this one is still trying.
		defer p.gate.release(probe)
	}

	var lastErr error
	for attempt := 1; attempt <= p.cfg.MaxAttempts; attempt++ {
		if attempt > 1 {
			if err := sleep(ctx, p.cfg.RetryBackoff<<(attempt-2)); err != nil {
				return "", lastErr
			}
		}
		status, raw, wrote, err := p.post(ctx, body)
		switch {
		case err != nil:
			if ctx.Err() != nil {
				return "", errors.New("whatsappgateway: request cancelled")
			}
			if wrote {
				// The gateway may have received the message and sent it. It has no idempotency key, so a try
				// inside this call could send it twice: leave the decision to the delivery layer.
				return "", err
			}
			lastErr = err // nothing reached the gateway (connection refused, DNS): safe to try again
		case status == http.StatusUnauthorized || status == http.StatusForbidden:
			p.gate.markDown(p.cfg.ProbeAfter)
			p.log.ErrorContext(ctx, "ALERT whatsapp gateway session is not logged in: scan the QR code again; messages go to the next provider",
				"provider", Name, "status", status)
			return "", p.unavailable()
		case status >= 500:
			// The gateway took the request and failed: the message may have gone out, so it is not retried here.
			return "", fmt.Errorf("whatsappgateway: gateway answered %d", status)
		case status == http.StatusTooManyRequests:
			return "", errors.New("whatsappgateway: gateway answered 429") // the consumer retries later
		case status >= 200 && status < 300:
			p.gate.markUp(p.log)
			sent, err := parseResult(raw, to)
			if err != nil {
				return "", notify.Permanent(err)
			}
			if !sent {
				return "", notify.Permanent(errors.New("whatsappgateway: gateway did not send the message"))
			}
			return "", nil
		default:
			return "", notify.Permanent(fmt.Errorf("whatsappgateway: gateway answered %d", status))
		}
	}
	return "", lastErr
}

// post does one request, after the rate limit allows it.
// wrote says whether the whole request left this process; when it is false and err is set, nothing reached the
// gateway.
func (p *Provider) post(ctx context.Context, body []byte) (status int, raw []byte, wrote bool, err error) {
	// The trace hook runs on the transport's goroutine and can fire after Do has returned (timeout, cancel), so the
	// flag is atomic.
	var sent atomic.Bool
	if err := p.gate.wait(ctx); err != nil {
		return 0, nil, false, err
	}
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(i httptrace.WroteRequestInfo) { sent.Store(i.Err == nil) },
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.BaseURL+"/send_message", bytes.NewReader(body))
	if err != nil {
		return 0, nil, false, errors.New("whatsappgateway: bad base url")
	}
	req.Header.Set("X-Api-Token", p.cfg.Token)
	req.Header.Set("Content-Type", "application/json")
	// The headless header is left out on purpose: the gateway must send before it answers.
	resp, err := p.cfg.HTTP.Do(req)
	if err != nil {
		return 0, nil, sent.Load(), errors.New("whatsappgateway: request failed: " + strings.ReplaceAll(err.Error(), p.cfg.Token, "***"))
	}
	defer resp.Body.Close()
	raw, _ = io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	return resp.StatusCode, raw, true, nil
}

func (p *Provider) unavailable() error {
	return fmt.Errorf("%w: whatsapp gateway session is not logged in", notify.ErrProviderUnavailable)
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// FormatNumber turns a stored number into the gateway format: country code first, digits only, no plus sign.
// Spaces, dots, dashes and brackets are dropped and one leading plus is allowed; anything else is malformed.
// Ten digits get the country code; eleven digits with a leading 0 (the trunk prefix) lose it first.
func FormatNumber(raw, countryCode string) (string, error) {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "+")
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-' || r == '.' || r == '(' || r == ')':
		default:
			return "", errors.New("whatsappgateway: recipient number is malformed")
		}
	}
	d := b.String()
	if len(d) == 11 && d[0] == '0' {
		d = d[1:]
	}
	if len(d) == 10 {
		d = countryCode + d
	}
	if len(d) < 11 || len(d) > 15 || d[0] == '0' {
		return "", errors.New("whatsappgateway: recipient number is malformed")
	}
	return d, nil
}
