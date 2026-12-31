// Package smtpmail sends plain text email through an SMTP server. It is the email provider behind notify.Provider.
package smtpmail

import (
	"context"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

// Name is the registry name and the value stored in notifications.provider.
const Name = "smtp"

// Config holds the server settings. They come from the environment, never from the repository.
type Config struct {
	Host     string
	Port     string // empty means 587
	Username string
	Password string
	// From is the sender address, for example "Shop <receipts@example.com>".
	From string
	// SendMail sends one message. Nil means smtp.SendMail (STARTTLS when the server offers it). Tests replace it.
	SendMail func(addr string, a smtp.Auth, from string, to []string, msg []byte) error
	Now      func() time.Time
}

// Provider implements notify.Provider.
type Provider struct {
	cfg  Config
	from *mail.Address
}

// New checks the configuration and returns the provider.
func New(cfg Config) (*Provider, error) {
	if cfg.Host == "" || cfg.From == "" {
		return nil, errors.New("smtpmail: host and from address are required")
	}
	from, err := mail.ParseAddress(cfg.From)
	if err != nil {
		return nil, fmt.Errorf("smtpmail: from address: %w", err)
	}
	if cfg.Port == "" {
		cfg.Port = "587"
	}
	if cfg.SendMail == nil {
		cfg.SendMail = smtp.SendMail
	}
	return &Provider{cfg: cfg, from: from}, nil
}

// Name is the registry name.
func (p *Provider) Name() string { return Name }

// Channel is email.
func (p *Provider) Channel() notify.Channel { return notify.ChannelEmail }

// Send builds the message and hands it to the server. The returned id is the Message-ID header.
func (p *Provider) Send(ctx context.Context, m notify.Message) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	to, err := mail.ParseAddress(m.To.Email)
	if err != nil || strings.ContainsAny(m.To.Email, "\r\n") {
		return "", notify.Permanent(errors.New("smtpmail: recipient address is not valid"))
	}
	now := time.Now()
	if p.cfg.Now != nil {
		now = p.cfg.Now()
	}
	msgID := "<" + uuid.NewString() + "@" + p.from.Address[strings.LastIndex(p.from.Address, "@")+1:] + ">"
	if m.ID != "" { // the notification id: a repeated send carries the same Message-ID
		msgID = "<" + m.ID + "@" + p.from.Address[strings.LastIndex(p.from.Address, "@")+1:] + ">"
	}
	var b strings.Builder
	h := func(k, v string) { b.WriteString(k + ": " + v + "\r\n") }
	from := *p.from
	if name := oneLine(m.FromName); name != "" {
		from.Name = name
	}
	h("From", from.String())
	h("To", to.String())
	h("Subject", mime.QEncoding.Encode("utf-8", oneLine(m.Subject)))
	h("Date", now.Format(time.RFC1123Z))
	h("Message-ID", msgID)
	h("MIME-Version", "1.0")
	h("Content-Type", `text/plain; charset="utf-8"`)
	h("Content-Transfer-Encoding", "8bit")
	b.WriteString("\r\n" + strings.ReplaceAll(strings.ReplaceAll(m.Text, "\r\n", "\n"), "\n", "\r\n") + "\r\n")

	var auth smtp.Auth
	if p.cfg.Username != "" {
		auth = smtp.PlainAuth("", p.cfg.Username, p.cfg.Password, p.cfg.Host)
	}
	if err := p.cfg.SendMail(net.JoinHostPort(p.cfg.Host, p.cfg.Port), auth, p.from.Address, []string{to.Address}, []byte(b.String())); err != nil {
		var te *textproto.Error
		if errors.As(err, &te) && te.Code >= 500 && te.Code < 600 {
			return "", notify.Permanent(fmt.Errorf("smtpmail: server refused the message (%d)", te.Code))
		}
		return "", errors.New("smtpmail: send failed") // retried; the cause may name the server, not the message
	}
	return msgID, nil
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }
