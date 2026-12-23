package smtpmail

import (
	"context"
	"errors"
	"net/smtp"
	"net/textproto"
	"strings"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

type sent struct {
	addr string
	from string
	to   []string
	msg  string
}

func newProvider(t *testing.T, fn func(addr string, a smtp.Auth, from string, to []string, msg []byte) error) *Provider {
	t.Helper()
	p, err := New(Config{Host: "smtp.example.com", From: "Shop A <receipts@shop.example>", SendMail: fn,
		Now: func() time.Time { return time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC) }})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestSendBuildsAPlainTextMessage(t *testing.T) {
	var got sent
	p := newProvider(t, func(addr string, _ smtp.Auth, from string, to []string, msg []byte) error {
		got = sent{addr, from, to, string(msg)}
		return nil
	})
	id, err := p.Send(context.Background(), notify.Message{ID: "abc", To: notify.Recipient{Email: "asha@example.com"},
		Content: notify.Content{Subject: "Receipt – gold", Text: "line one\nline two"}})
	if err != nil {
		t.Fatal(err)
	}
	if got.addr != "smtp.example.com:587" || got.from != "receipts@shop.example" || len(got.to) != 1 || got.to[0] != "asha@example.com" {
		t.Errorf("envelope %+v", got)
	}
	if id != "<abc@shop.example>" || !strings.Contains(got.msg, "Message-ID: <abc@shop.example>\r\n") {
		t.Errorf("id %q\n%s", id, got.msg)
	}
	for _, want := range []string{"Subject: =?utf-8?q?Receipt_=E2=80=93_gold?=\r\n", "To: <asha@example.com>\r\n", "From: \"Shop A\" <receipts@shop.example>\r\n",
		"Content-Type: text/plain; charset=\"utf-8\"\r\n", "\r\n\r\nline one\r\nline two\r\n"} {
		if !strings.Contains(got.msg, want) {
			t.Errorf("message lacks %q:\n%s", want, got.msg)
		}
	}
}

func TestSendBracketsAnIPv6Host(t *testing.T) {
	var addr string
	p, err := New(Config{Host: "::1", Port: "2525", From: "receipts@shop.example",
		SendMail: func(a string, _ smtp.Auth, _ string, _ []string, _ []byte) error { addr = a; return nil }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Send(context.Background(), notify.Message{ID: "x", To: notify.Recipient{Email: "a@example.com"},
		Content: notify.Content{Subject: "s", Text: "t"}}); err != nil {
		t.Fatal(err)
	}
	if addr != "[::1]:2525" {
		t.Fatalf("address %q", addr)
	}
}

func TestSendRefusesHeaderInjectionInTheAddress(t *testing.T) {
	called := false
	p := newProvider(t, func(string, smtp.Auth, string, []string, []byte) error { called = true; return nil })
	for _, bad := range []string{"a@b.com\r\nBcc: x@y.com", "not an address", ""} {
		_, err := p.Send(context.Background(), notify.Message{To: notify.Recipient{Email: bad}, Content: notify.Content{Subject: "s", Text: "t"}})
		if !errors.Is(err, notify.ErrPermanent) {
			t.Errorf("%q: %v", bad, err)
		}
	}
	if called {
		t.Error("a bad address reached the server")
	}
}

func TestSubjectCannotInjectHeaders(t *testing.T) {
	var msg string
	p := newProvider(t, func(_ string, _ smtp.Auth, _ string, _ []string, m []byte) error { msg = string(m); return nil })
	if _, err := p.Send(context.Background(), notify.Message{To: notify.Recipient{Email: "a@b.com"},
		Content: notify.Content{Subject: "hi\r\nBcc: evil@x.com", Text: "t"}}); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(msg, "\r\nBcc:") {
		t.Errorf("subject injected a header:\n%s", msg)
	}
}

func TestSendClassifiesServerAnswers(t *testing.T) {
	cases := []struct {
		err       error
		permanent bool
	}{{&textproto.Error{Code: 550, Msg: "no such user"}, true}, {&textproto.Error{Code: 451, Msg: "try later"}, false}, {errors.New("dial tcp: refused"), false}}
	for _, c := range cases {
		p := newProvider(t, func(string, smtp.Auth, string, []string, []byte) error { return c.err })
		_, err := p.Send(context.Background(), notify.Message{To: notify.Recipient{Email: "a@b.com"}, Content: notify.Content{Subject: "s", Text: "t"}})
		if err == nil || errors.Is(err, notify.ErrPermanent) != c.permanent {
			t.Errorf("%v: got %v", c.err, err)
		}
	}
}

func TestNewChecksTheConfig(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Error("empty config")
	}
	if _, err := New(Config{Host: "h", From: "not an address"}); err == nil {
		t.Error("bad from")
	}
	var _ notify.Provider = (*Provider)(nil)
}

func TestSendUsesTheShopAsSenderName(t *testing.T) {
	var got sent
	p := newProvider(t, func(addr string, _ smtp.Auth, from string, to []string, msg []byte) error {
		got = sent{addr, from, to, string(msg)}
		return nil
	})
	m := notify.Message{ID: "x", FromName: "Ram \"Gold\"\r\nBcc: x@y.com", To: notify.Recipient{Email: "a@example.com"},
		Content: notify.Content{Subject: "s", Text: "t"}}
	if _, err := p.Send(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if got.from != "receipts@shop.example" || !strings.Contains(got.msg, "From: \"Ram \\\"Gold\\\" Bcc: x@y.com\" <receipts@shop.example>\r\n") ||
		strings.Contains(got.msg, "\r\nBcc:") {
		t.Fatalf("%s", got.msg)
	}
}
