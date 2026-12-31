package auth_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/eventstest"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/server"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

const goodPassword = "correct horse battery"

var quiet = slog.New(slog.NewTextHandler(io.Discard, nil))

// clock is a settable time source.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// captureSender remembers the codes it was asked to send.
type captureSender struct {
	mu   sync.Mutex
	sent []sentOTP
	err  error
	// flush lets the event consumer deliver what the requests queued before a read.
	flush func()
}

type sentOTP struct{ Phone, OTP string }

func (s *captureSender) SendReceipt(context.Context, string, notify.Receipt) error { return nil }

// count is how many codes were delivered so far.
func (s *captureSender) count() int {
	if s.flush != nil {
		s.flush()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sent)
}

func (s *captureSender) setErr(err error) {
	s.mu.Lock()
	s.err = err
	s.mu.Unlock()
}

func (s *captureSender) SendOTP(_ context.Context, phone string, _ notify.Purpose, otp string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return s.err
	}
	s.sent = append(s.sent, sentOTP{phone, otp})
	return nil
}

func (s *captureSender) last(t *testing.T) sentOTP {
	t.Helper()
	if s.flush != nil {
		s.flush()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.sent) == 0 {
		t.Fatal("no otp sent")
	}
	return s.sent[len(s.sent)-1]
}

type env struct {
	DB     *testutil.DB
	Svc    *auth.Service
	Clock  *clock
	Sender *captureSender
	Events *eventstest.World
	App    *fiber.App
	A, B   testutil.Tenant
}

func (e *env) ctx(t testutil.Tenant) context.Context {
	return db.WithTenantID(context.Background(), t.ID)
}

func newEnv(t *testing.T, cfg auth.Config) *env {
	t.Helper()
	d := testutil.NewDB(t)
	e := &env{DB: d, Clock: &clock{t: time.Now().Truncate(time.Second)}, Sender: &captureSender{}}
	e.A = d.SeedTenant(t, "Shop A", "a.test", "active")
	e.B = d.SeedTenant(t, "Shop B", "b.test", "active")
	cfg.Secret = []byte("0123456789abcdef0123456789abcdef")
	e.Events = eventstest.New(t, d.App, d.Admin, e.Sender)
	e.Sender.flush = func() { e.Events.Settle(t) }
	// No event a test produced may hold a code or a password.
	t.Cleanup(func() {
		secrets := []string{goodPassword}
		e.Sender.mu.Lock()
		for _, c := range e.Sender.sent {
			secrets = append(secrets, c.OTP)
		}
		e.Sender.mu.Unlock()
		eventstest.AssertNoSecrets(t, d.Admin, secrets...)
	})
	svc, err := auth.NewService(d.App, e.Events.Dispatcher, cfg, quiet)
	if err != nil {
		t.Fatal(err)
	}
	svc.Now = e.Clock.Now
	e.Svc = svc
	app, err := server.New(server.Deps{
		Logger: quiet, DB: d.App, Auth: svc,
		Resolver: &tenancy.Resolver{Store: tenancy.PGStore{Pool: d.App}},
	})
	if err != nil {
		t.Fatal(err)
	}
	e.App = app
	return e
}

// seedStaff inserts a staff user with a real password hash and returns its internal id.
func (e *env) seedStaff(t *testing.T, tn testutil.Tenant, email, role string) int64 {
	t.Helper()
	h, err := auth.HashPassword(goodPassword)
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := e.DB.Admin.QueryRow(context.Background(),
		`INSERT INTO staff_users (tenant_id, email, role, password_hash) VALUES ($1, $2, $3::staff_role_t, $4) RETURNING id`,
		tn.ID, email, role, h).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func (e *env) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := e.DB.Admin.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func (e *env) auditCount(t *testing.T, tn testutil.Tenant, action string) int {
	return e.count(t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND action = $2`, tn.ID, action)
}

// loginCustomer runs the whole OTP flow and returns the tokens.
func (e *env) loginCustomer(t *testing.T, tn testutil.Tenant, phone string) auth.Tokens {
	t.Helper()
	if _, err := e.Svc.RequestOTP(e.ctx(tn), phone, auth.Meta{IP: "10.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	tok, err := e.Svc.VerifyOTP(e.ctx(tn), phone, e.Sender.last(t).OTP, auth.Meta{IP: "10.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func isRateLimited(err error) (*auth.RateLimitedError, bool) {
	var rl *auth.RateLimitedError
	return rl, errors.As(err, &rl)
}

// call sends a JSON request to the app for host and returns status, headers' Retry-After and the body.
func (e *env) call(t *testing.T, method, host, path, bearer string, body any) (int, string, map[string]any) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, rd)
	req.Host = host
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := e.App.Test(req, fiber.TestConfig{Timeout: 30 * time.Second, FailOnTimeout: true})
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(raw, &m)
	return resp.StatusCode, resp.Header.Get("Retry-After"), m
}

func sha(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

var ctxBG = context.Background()

var errTest = errors.New("provider down")

func jsonBody(v any) io.Reader {
	b, _ := json.Marshal(v)
	return bytes.NewReader(b)
}

func base32NoPad(s string) ([]byte, error) {
	return base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(s)
}

func base32Text(b []byte) string {
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(b)
}
