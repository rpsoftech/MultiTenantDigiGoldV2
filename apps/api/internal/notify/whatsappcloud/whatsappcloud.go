// Package whatsappcloud sends WhatsApp template messages through the WhatsApp Business Cloud API and reads its
// delivery status callbacks. It is one WhatsApp provider behind notify.Provider; another one is added by writing
// another package and registering it under its own name.
package whatsappcloud

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

// Name is the registry name and the value stored in notifications.provider.
const Name = "whatsapp_cloud"

// Config holds the account settings. They come from the environment, never from the repository.
type Config struct {
	PhoneNumberID string
	AccessToken   string
	// AppSecret signs status callbacks (X-Hub-Signature-256).
	AppSecret string
	// APIBase is the Graph API root, for example https://graph.facebook.com/v21.0. Tests point it at a local server.
	APIBase string
	// Language is the template language code. Empty means en.
	Language string
	// CountryCode is put before a ten digit number. Empty means 91.
	CountryCode string
	HTTP        *http.Client
}

// Provider implements notify.Provider and notify.StatusReceiver.
type Provider struct{ cfg Config }

// New checks the configuration and returns the provider.
func New(cfg Config) (*Provider, error) {
	if cfg.PhoneNumberID == "" || cfg.AccessToken == "" || cfg.AppSecret == "" {
		return nil, errors.New("whatsappcloud: phone number id, access token and app secret are required")
	}
	if cfg.APIBase == "" {
		cfg.APIBase = "https://graph.facebook.com/v21.0"
	}
	if cfg.Language == "" {
		cfg.Language = "en"
	}
	if cfg.CountryCode == "" {
		cfg.CountryCode = "91"
	}
	if cfg.HTTP == nil {
		cfg.HTTP = &http.Client{Timeout: 15 * time.Second}
	}
	cfg.APIBase = strings.TrimRight(cfg.APIBase, "/")
	return &Provider{cfg: cfg}, nil
}

// Name is the registry name.
func (p *Provider) Name() string { return Name }

// Channel is WhatsApp.
func (p *Provider) Channel() notify.Channel { return notify.ChannelWhatsApp }

type textParam struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type component struct {
	Type       string      `json:"type"`
	SubType    string      `json:"sub_type,omitempty"`
	Index      string      `json:"index,omitempty"`
	Parameters []textParam `json:"parameters"`
}

// Send posts the template message. Nothing about the content is kept in an error.
func (p *Provider) Send(ctx context.Context, m notify.Message) (string, error) {
	to := p.number(m.To.Phone)
	if to == "" {
		return "", notify.Permanent(errors.New("whatsappcloud: recipient has no usable number"))
	}
	params := make([]textParam, len(m.Params))
	for i, v := range m.Params {
		params[i] = textParam{Type: "text", Text: v}
	}
	comps := []component{{Type: "body", Parameters: params}}
	if strings.HasPrefix(m.Kind, "otp.") && len(m.Params) == 1 {
		// Authentication templates carry the code in the copy code button as well.
		comps = append(comps, component{Type: "button", SubType: "url", Index: "0", Parameters: params})
	}
	body, err := json.Marshal(map[string]any{
		"messaging_product": "whatsapp", "to": to, "type": "template",
		"template": map[string]any{"name": m.Template, "language": map[string]string{"code": p.cfg.Language}, "components": comps},
	})
	if err != nil {
		return "", notify.Permanent(err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.cfg.APIBase+"/"+p.cfg.PhoneNumberID+"/messages", bytes.NewReader(body))
	if err != nil {
		return "", notify.Permanent(err)
	}
	req.Header.Set("Authorization", "Bearer "+p.cfg.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	resp, err := p.cfg.HTTP.Do(req)
	if err != nil {
		return "", errors.New("whatsappcloud: request failed: " + redact(err.Error(), p.cfg.AccessToken)) // retried
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode/100 != 2 {
		err := fmt.Errorf("whatsappcloud: api answered %d: %s", resp.StatusCode, apiError(raw))
		switch resp.StatusCode {
		case http.StatusBadRequest, http.StatusNotFound, http.StatusUnprocessableEntity:
			return "", notify.Permanent(err)
		}
		return "", err
	}
	var out struct {
		Messages []struct {
			ID string `json:"id"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(raw, &out); err != nil || len(out.Messages) == 0 || out.Messages[0].ID == "" {
		return "", errors.New("whatsappcloud: api answer has no message id")
	}
	return out.Messages[0].ID, nil
}

func apiError(raw []byte) string {
	var e struct {
		Error struct {
			Message string `json:"message"`
			Code    int    `json:"code"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &e) != nil || e.Error.Message == "" {
		return "no detail"
	}
	return "code " + strconv.Itoa(e.Error.Code) + ": " + e.Error.Message
}

func redact(s, secret string) string {
	if secret == "" {
		return s
	}
	return strings.ReplaceAll(s, secret, "***")
}

// number turns a stored number into the digits WhatsApp wants: country code first, no plus sign.
func (p *Provider) number(raw string) string {
	var b strings.Builder
	for _, r := range raw {
		if r >= '0' && r <= '9' {
			b.WriteRune(r)
		}
	}
	d := b.String()
	if len(d) == 10 {
		return p.cfg.CountryCode + d
	}
	if len(d) < 11 || len(d) > 15 {
		return ""
	}
	return d
}

// ParseStatus verifies the X-Hub-Signature-256 header and returns the status reports in the body.
func (p *Provider) ParseStatus(header http.Header, body []byte) ([]notify.StatusUpdate, error) {
	sig, ok := strings.CutPrefix(header.Get("X-Hub-Signature-256"), "sha256=")
	if !ok {
		return nil, notify.ErrBadSignature
	}
	want := hmac.New(sha256.New, []byte(p.cfg.AppSecret))
	want.Write(body)
	got, err := hex.DecodeString(sig)
	if err != nil || !hmac.Equal(got, want.Sum(nil)) {
		return nil, notify.ErrBadSignature
	}
	var in struct {
		Entry []struct {
			Changes []struct {
				Value struct {
					Statuses []struct {
						ID        string `json:"id"`
						Status    string `json:"status"`
						Timestamp string `json:"timestamp"`
						Errors    []struct {
							Code  int    `json:"code"`
							Title string `json:"title"`
						} `json:"errors"`
					} `json:"statuses"`
				} `json:"value"`
			} `json:"changes"`
		} `json:"entry"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return nil, notify.ErrBadCallback
	}
	var out []notify.StatusUpdate
	for _, e := range in.Entry {
		for _, c := range e.Changes {
			for _, s := range c.Value.Statuses {
				u := notify.StatusUpdate{ProviderMessageID: s.ID}
				switch s.Status {
				case "sent":
					u.Status = notify.StatusSent
				case "delivered":
					u.Status = notify.StatusDelivered
				case "read":
					u.Status = notify.StatusRead
				case "failed":
					u.Status = notify.StatusFailed
				default:
					continue
				}
				if secs, err := strconv.ParseInt(s.Timestamp, 10, 64); err == nil {
					u.At = time.Unix(secs, 0).UTC()
				}
				if len(s.Errors) > 0 {
					u.Error = "code " + strconv.Itoa(s.Errors[0].Code) + ": " + s.Errors[0].Title
				}
				out = append(out, u)
			}
		}
	}
	return out, nil
}
