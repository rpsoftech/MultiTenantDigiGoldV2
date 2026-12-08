package whatsappcloud

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

const token = "EAAB-secret-token"

func newProvider(t *testing.T, h http.HandlerFunc) *Provider {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	p, err := New(Config{PhoneNumberID: "555", AccessToken: token, AppSecret: "appsecret", APIBase: srv.URL + "/v21.0/"})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func msg(kind string, params ...string) notify.Message {
	return notify.Message{ID: "n1", Kind: kind, To: notify.Recipient{Phone: "9876543210"},
		Content: notify.Content{Template: "receipt_withdrawal", Params: params, Text: "full text"}}
}

func TestSendPostsATemplateMessageAndReturnsTheMessageID(t *testing.T) {
	var got map[string]any
	var auth, path string
	p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
		auth, path = r.Header.Get("Authorization"), r.URL.Path
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"messages":[{"id":"wamid.ABC"}]}`)
	})
	id, err := p.Send(context.Background(), msg("receipt.withdrawal", "Shop", "gold"))
	if err != nil || id != "wamid.ABC" {
		t.Fatalf("%q %v", id, err)
	}
	if auth != "Bearer "+token || path != "/v21.0/555/messages" {
		t.Errorf("auth %q path %q", auth, path)
	}
	if got["to"] != "919876543210" || got["type"] != "template" || got["messaging_product"] != "whatsapp" {
		t.Errorf("body %v", got)
	}
	tpl := got["template"].(map[string]any)
	comps := tpl["components"].([]any)
	if tpl["name"] != "receipt_withdrawal" || len(comps) != 1 {
		t.Fatalf("template %v", tpl)
	}
	params := comps[0].(map[string]any)["parameters"].([]any)
	if len(params) != 2 || params[0].(map[string]any)["text"] != "Shop" {
		t.Errorf("params %v", params)
	}
}

func TestOTPTemplatesAlsoFillTheCopyCodeButton(t *testing.T) {
	var got struct {
		Template struct {
			Components []struct {
				Type    string `json:"type"`
				SubType string `json:"sub_type"`
			} `json:"components"`
		} `json:"template"`
	}
	p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&got)
		_, _ = io.WriteString(w, `{"messages":[{"id":"x"}]}`)
	})
	if _, err := p.Send(context.Background(), msg(notify.KindOTPLogin, "482913")); err != nil {
		t.Fatal(err)
	}
	if len(got.Template.Components) != 2 || got.Template.Components[1].Type != "button" || got.Template.Components[1].SubType != "url" {
		t.Errorf("components %+v", got.Template.Components)
	}
}

func TestSendClassifiesFailures(t *testing.T) {
	cases := []struct {
		status    int
		permanent bool
	}{{400, true}, {404, true}, {422, true}, {401, false}, {429, false}, {500, false}, {503, false}}
	for _, c := range cases {
		p := newProvider(t, func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, `{"error":{"message":"nope","code":131030}}`)
		})
		_, err := p.Send(context.Background(), msg("receipt.withdrawal", "a"))
		if err == nil || errors.Is(err, notify.ErrPermanent) != c.permanent {
			t.Errorf("status %d: err %v, permanent want %v", c.status, err, c.permanent)
		}
		if err != nil && strings.Contains(err.Error(), token) {
			t.Errorf("status %d: error leaks the token", c.status)
		}
	}
}

func TestSendNeverLeaksTheTokenFromATransportError(t *testing.T) {
	p, _ := New(Config{PhoneNumberID: "555", AccessToken: token, AppSecret: "s", APIBase: "http://127.0.0.1:1/" + token})
	_, err := p.Send(context.Background(), msg("receipt.withdrawal", "a"))
	if err == nil || strings.Contains(err.Error(), token) || errors.Is(err, notify.ErrPermanent) {
		t.Errorf("err %v", err)
	}
}

func TestSendRefusesAnUnusableNumberAndAnAnswerWithoutAnID(t *testing.T) {
	p := newProvider(t, func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{}`) })
	m := msg("receipt.withdrawal", "a")
	m.To.Phone = "12345"
	if _, err := p.Send(context.Background(), m); !errors.Is(err, notify.ErrPermanent) {
		t.Errorf("short number: %v", err)
	}
	if _, err := p.Send(context.Background(), msg("receipt.withdrawal", "a")); err == nil || errors.Is(err, notify.ErrPermanent) {
		t.Errorf("no id: %v", err)
	}
}

func TestNumberFormats(t *testing.T) {
	p, _ := New(Config{PhoneNumberID: "1", AccessToken: "t", AppSecret: "s"})
	for in, want := range map[string]string{"9876543210": "919876543210", "+91 98765-43210": "919876543210", "919876543210": "919876543210", "123": "", "": ""} {
		if got := p.number(in); got != want {
			t.Errorf("%q -> %q, want %q", in, got, want)
		}
	}
}

func sign(secret string, body []byte) http.Header {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return http.Header{"X-Hub-Signature-256": {"sha256=" + hex.EncodeToString(m.Sum(nil))}}
}

const callback = `{"entry":[{"changes":[{"value":{"statuses":[
 {"id":"wamid.1","status":"delivered","timestamp":"1765000000"},
 {"id":"wamid.2","status":"failed","timestamp":"1765000001","errors":[{"code":131026,"title":"Message undeliverable"}]},
 {"id":"wamid.3","status":"read","timestamp":"1765000002"},
 {"id":"wamid.4","status":"sent","timestamp":"1765000003"},
 {"id":"wamid.5","status":"something_new"}]}}]}]}`

func TestParseStatusChecksTheSignatureThenMapsStatuses(t *testing.T) {
	p, _ := New(Config{PhoneNumberID: "1", AccessToken: "t", AppSecret: "appsecret"})
	body := []byte(callback)
	ups, err := p.ParseStatus(sign("appsecret", body), body)
	if err != nil {
		t.Fatal(err)
	}
	if len(ups) != 4 { // the unknown status is skipped
		t.Fatalf("%d updates: %+v", len(ups), ups)
	}
	want := []notify.Status{notify.StatusDelivered, notify.StatusFailed, notify.StatusRead, notify.StatusSent}
	for i, u := range ups {
		if u.Status != want[i] || u.ProviderMessageID != "wamid."+string(rune('1'+i)) || u.At.IsZero() {
			t.Errorf("update %d: %+v", i, u)
		}
	}
	if ups[1].Error != "code 131026: Message undeliverable" {
		t.Errorf("error %q", ups[1].Error)
	}
}

func TestParseStatusRejectsForgedTamperedAndUnsignedCallbacks(t *testing.T) {
	p, _ := New(Config{PhoneNumberID: "1", AccessToken: "t", AppSecret: "appsecret"})
	body := []byte(callback)
	for name, h := range map[string]http.Header{
		"wrong secret": sign("other", body),
		"unsigned":     {},
		"not hex":      {"X-Hub-Signature-256": {"sha256=zz"}},
		"no prefix":    {"X-Hub-Signature-256": {strings.TrimPrefix(sign("appsecret", body).Get("X-Hub-Signature-256"), "sha256=")}},
		"tampered":     sign("appsecret", []byte(callback+" ")),
	} {
		if _, err := p.ParseStatus(h, body); !errors.Is(err, notify.ErrBadSignature) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := p.ParseStatus(sign("appsecret", []byte("{")), []byte("{")); !errors.Is(err, notify.ErrBadCallback) {
		t.Errorf("garbage body: %v", err)
	}
}

func TestNewNeedsItsSettings(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Error("empty config accepted")
	}
	var _ notify.Provider = (*Provider)(nil)
	var _ notify.StatusReceiver = (*Provider)(nil)
}
