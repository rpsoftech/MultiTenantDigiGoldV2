package auth_test

import (
	"context"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/testutil"
)

const (
	forgotPath = "/v1/auth/staff/password/forgot"
	resetPath  = "/v1/auth/staff/password/reset"
)

var resetLink = regexp.MustCompile(`https://([^/\s]+)/admin/reset#token=(pr_[A-Za-z0-9_-]+)`)

// mailEnv adds the reset mailer to the consumer, with a recorder for the email provider.
func mailEnv(t *testing.T, e *env) *notify.Recorder {
	t.Helper()
	rec := &notify.Recorder{Flush: func() { e.Events.Settle(t) }}
	auth.PasswordResetMailer{DB: e.DB.App, Providers: []notify.Provider{rec}, Log: quiet, Now: e.Clock.Now}.Register(e.Events.Consumer)
	return rec
}

func errorCode(body map[string]any) string {
	m, _ := body["error"].(map[string]any)
	code, _ := m["code"].(string)
	return code
}

func (e *env) forgot(t *testing.T, host, email string) (int, string) {
	t.Helper()
	status, _, body := e.call(t, "POST", host, forgotPath, "", map[string]string{"email": email})
	return status, errorCode(body)
}

func (e *env) reset(t *testing.T, host, token, next string) (int, string) {
	t.Helper()
	status, _, body := e.call(t, "POST", host, resetPath, "", map[string]string{"token": token, "new_password": next})
	return status, errorCode(body)
}

// token asks for a link and returns the token of the message that arrives.
func (e *env) token(t *testing.T, rec *notify.Recorder, tn testutil.Tenant, host, email string) string {
	t.Helper()
	before := rec.MessageCount()
	if status, code := e.forgot(t, host, email); status != 202 {
		t.Fatalf("forgot: %d %s", status, code)
	}
	if n := rec.MessageCount(); n != before+1 {
		t.Fatalf("messages: %d, want %d", n, before+1)
	}
	msg := rec.Messages[len(rec.Messages)-1]
	found := resetLink.FindStringSubmatch(msg.Text)
	if found == nil || found[1] != host || msg.To.Email != email {
		t.Fatalf("message to %q for %s: %q", msg.To.Email, host, msg.Text)
	}
	return found[2]
}

func TestForgottenPasswordIsReplacedOnceAndSignsEverySessionOut(t *testing.T) {
	e := newEnv(t, auth.Config{})
	rec := mailEnv(t, e)
	id := e.seedStaff(t, e.A, "c@a.test", "counter_staff")
	e.seedStaff(t, e.A, "other@a.test", "accountant")
	mine := e.staffSession(t, e.A, "c@a.test")
	colleague := e.staffSession(t, e.A, "other@a.test")

	before := e.passwordHash(t, id)

	token := e.token(t, rec, e.A, "a.test", "c@a.test")
	if n := e.count(t, `SELECT count(*) FROM staff_password_resets WHERE token_hash = $1`, sha(token)); n != 1 {
		t.Fatalf("stored hash: %d", n)
	}
	for _, table := range []string{"staff_password_resets", "events", "audit_logs"} {
		if n := e.count(t, `SELECT count(*) FROM `+table+` r WHERE r::text LIKE '%' || $1 || '%'`, token); n != 0 {
			t.Fatalf("the token is stored in %s", table)
		}
	}
	if status, code := e.reset(t, "a.test", token, "short"); status != 400 || code != "weak_password" {
		t.Fatalf("weak: %d %s", status, code)
	}
	if status, code := e.reset(t, "a.test", token, nextPassword); status != 204 {
		t.Fatalf("reset: %d %s", status, code)
	}
	ctx := e.ctx(e.A)
	if _, err := e.Svc.Authenticate(ctx, mine.AccessToken); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("a session survived the reset: %v", err)
	}
	if _, err := e.Svc.Refresh(ctx, mine.RefreshToken, m2); !errors.Is(err, auth.ErrUnauthorized) {
		t.Fatalf("a session still refreshes: %v", err)
	}
	if _, err := e.Svc.Authenticate(ctx, colleague.AccessToken); err != nil {
		t.Fatalf("a colleague was signed out: %v", err)
	}
	if _, err := e.Svc.StaffLogin(ctx, "c@a.test", goodPassword, m2); !errors.Is(err, auth.ErrInvalidCredentials) {
		t.Fatalf("the old password still signs in: %v", err)
	}
	if _, err := e.Svc.StaffLogin(ctx, "c@a.test", nextPassword, m2); err != nil {
		t.Fatalf("new password: %v", err)
	}
	// Used is used, even if the account somehow holds the old password hash again.
	restore := func(hash string) {
		if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE staff_users SET password_hash = $1 WHERE id = $2`, hash, id); err != nil {
			t.Fatal(err)
		}
	}
	replaced := e.passwordHash(t, id)
	restore(before)
	if status, code := e.reset(t, "a.test", token, "yet another passphrase"); status != 400 || code != "invalid_reset" {
		t.Fatalf("second use: %d %s", status, code)
	}
	restore(replaced)
	if n := e.count(t, `SELECT count(*) FROM audit_logs WHERE tenant_id = $1 AND action = 'staff_password_reset' AND actor_id = $2`,
		e.A.ID, id); n != 1 {
		t.Fatalf("audit: %d", n)
	}
	if e.auditCount(t, e.A, "staff_password_reset_requested") != 1 || e.auditCount(t, e.A, "staff_password_reset_failed") != 1 {
		t.Fatal("the request or the refused use is not audited")
	}
}

func TestResetStillAsksForTheSecondFactor(t *testing.T) {
	e := mfaEnv(t, nil)
	rec := mailEnv(t, e)
	e.seedStaff(t, e.A, "o@a.test", "owner")
	enrolled(t, e, e.A, "o@a.test")
	if _, err := e.Svc.StaffLogin(e.ctx(e.A), "o@a.test", goodPassword, m2); err != nil {
		t.Fatal(err)
	}
	token := e.token(t, rec, e.A, "a.test", "o@a.test")
	status, _, body := e.call(t, "POST", "a.test", resetPath, "", map[string]string{"token": token, "new_password": nextPassword})
	if status != 204 || len(body) != 0 {
		t.Fatalf("a reset must not sign in: %d %v", status, body)
	}
	if n := e.count(t, `SELECT count(*) FROM staff_mfa_challenges WHERE consumed_at IS NULL`); n != 0 {
		t.Fatalf("a sign in started before the reset is still open: %d", n)
	}
	after, err := e.Svc.StaffLogin(e.ctx(e.A), "o@a.test", nextPassword, m2)
	if err != nil || after.MFA == nil || after.MFA.Status != auth.MFARequired || after.AccessToken != "" {
		t.Fatalf("want the second step: %+v %v", after, err)
	}
}

func TestForgotAnswersTheSameForAnyEmail(t *testing.T) {
	e := newEnv(t, auth.Config{StaffFailPerEmail: 2})
	rec := mailEnv(t, e)
	e.seedStaff(t, e.A, "c@a.test", "counter_staff")
	off := e.seedStaff(t, e.A, "off@a.test", "counter_staff")
	if _, err := e.DB.Admin.Exec(context.Background(), `UPDATE staff_users SET active = false WHERE id = $1`, off); err != nil {
		t.Fatal(err)
	}
	// Each address gets the same answers, up to and including the limit.
	for _, email := range []string{"c@a.test", "off@a.test", "nobody@a.test"} {
		for i, want := range []int{202, 202, 429} {
			if status, _ := e.forgot(t, "a.test", email); status != want {
				t.Fatalf("%s try %d: %d", email, i, status)
			}
		}
	}
	if n := rec.MessageCount(); n != 2 {
		t.Fatalf("only the active account gets mail: %d", n)
	}
	for _, m := range rec.Messages {
		if m.To.Email != "c@a.test" {
			t.Fatalf("mail to %s", m.To.Email)
		}
	}
	if status, code := e.forgot(t, "a.test", "not an address"); status != 400 || code != "bad_request" {
		t.Fatalf("bad address: %d %s", status, code)
	}
	if n := e.auditCount(t, e.A, "staff_password_reset_blocked"); n != 3 {
		t.Fatalf("blocked audited: %d", n)
	}
}

func TestResetLinkExpiresAndDiesWithThePassword(t *testing.T) {
	e := newEnv(t, auth.Config{})
	rec := mailEnv(t, e)
	e.seedStaff(t, e.A, "c@a.test", "counter_staff")

	old := e.token(t, rec, e.A, "a.test", "c@a.test")
	e.Clock.Advance(31 * time.Minute)
	if status, code := e.reset(t, "a.test", old, nextPassword); code != "invalid_reset" {
		t.Fatalf("expired: %d %s", status, code)
	}

	// Two links, one used: the other no longer fits the account.
	first := e.token(t, rec, e.A, "a.test", "c@a.test")
	second := e.token(t, rec, e.A, "a.test", "c@a.test")
	if status, code := e.reset(t, "a.test", second, nextPassword); status != 204 {
		t.Fatalf("reset: %d %s", status, code)
	}
	if status, code := e.reset(t, "a.test", first, "yet another passphrase"); code != "invalid_reset" {
		t.Fatalf("a link made for the replaced password worked: %d %s", status, code)
	}
}

func TestBadResetTokensAreRateLimited(t *testing.T) {
	e := newEnv(t, auth.Config{StaffFailPerIP: 3})
	rec := mailEnv(t, e)
	e.seedStaff(t, e.A, "c@a.test", "counter_staff")
	token := e.token(t, rec, e.A, "a.test", "c@a.test")
	for range 3 {
		if status, code := e.reset(t, "a.test", "pr_wrong", nextPassword); code != "invalid_reset" {
			t.Fatalf("%d %s", status, code)
		}
	}
	if status, code := e.reset(t, "a.test", token, nextPassword); status != 429 || code != "rate_limited" {
		t.Fatalf("want a limit: %d %s", status, code)
	}
	// The limit is checked before the new password is looked at or hashed.
	if status, code := e.reset(t, "a.test", token, "short"); status != 429 {
		t.Fatalf("a limited call reached the new password: %d %s", status, code)
	}
}

func TestResetLinkUsedTwiceAtOnceWorksOnce(t *testing.T) {
	e := newEnv(t, auth.Config{})
	rec := mailEnv(t, e)
	id := e.seedStaff(t, e.A, "c@a.test", "counter_staff")
	token := e.token(t, rec, e.A, "a.test", "c@a.test")

	// Hold the account, so that both calls are under way together.
	ctx := context.Background()
	tx, err := e.DB.Admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT 1 FROM staff_users WHERE id = $1 FOR UPDATE`, id); err != nil {
		t.Fatal(err)
	}
	// Two addresses: calls from one address already wait for each other at the rate limit.
	done := make(chan error, 2)
	for _, m := range []auth.Meta{m1, m2} {
		go func() { done <- e.Svc.ResetPassword(e.ctx(e.A), token, nextPassword, m) }()
	}
	select {
	case err := <-done:
		t.Fatalf("a reset did not wait for the account: %v", err)
	case <-time.After(time.Second):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	worked, refused := 0, 0
	for range 2 {
		switch err := <-done; {
		case err == nil:
			worked++
		case errors.Is(err, auth.ErrInvalidReset):
			refused++
		default:
			t.Fatal(err)
		}
	}
	if worked != 1 || refused != 1 {
		t.Fatalf("worked %d, refused %d", worked, refused)
	}
	if n := e.auditCount(t, e.A, "staff_password_reset"); n != 1 {
		t.Fatalf("audit: %d", n)
	}
}

func TestResetStaysInItsShop(t *testing.T) {
	e := newEnv(t, auth.Config{})
	rec := mailEnv(t, e)
	e.seedStaff(t, e.A, "c@shop.test", "counter_staff")
	idB := e.seedStaff(t, e.B, "c@shop.test", "counter_staff")
	before := e.passwordHash(t, idB)

	token := e.token(t, rec, e.A, "a.test", "c@shop.test")
	if status, code := e.reset(t, "b.test", token, nextPassword); code != "invalid_reset" {
		t.Fatalf("a link of shop A worked at shop B: %d %s", status, code)
	}
	if status, code := e.reset(t, "a.test", token, nextPassword); status != 204 {
		t.Fatalf("reset: %d %s", status, code)
	}
	if e.passwordHash(t, idB) != before {
		t.Fatal("the other shop's password changed")
	}
}

type flakyMail struct {
	*notify.Recorder
	fails int
}

func (f *flakyMail) Send(ctx context.Context, m notify.Message) (string, error) {
	if f.fails > 0 {
		f.fails--
		return "", errors.New("mail server down")
	}
	return f.Recorder.Send(ctx, m)
}

func TestResetMailIsRetriedAndSentOnce(t *testing.T) {
	e := newEnv(t, auth.Config{})
	rec := &notify.Recorder{}
	mail := &flakyMail{Recorder: rec, fails: 1}
	mailer := auth.PasswordResetMailer{DB: e.DB.App, Providers: []notify.Provider{mail}, Log: quiet, Now: e.Clock.Now}
	mailer.Register(e.Events.Consumer)
	e.seedStaff(t, e.A, "c@a.test", "counter_staff")
	if status, code := e.forgot(t, "a.test", "c@a.test"); status != 202 {
		t.Fatalf("forgot: %d %s", status, code)
	}
	e.Events.Settle(t)
	if n := rec.MessageCount(); n != 1 {
		t.Fatalf("messages after a retry: %d", n)
	}
	// The same event delivered again sends nothing.
	var ev events.Event
	if err := e.DB.Admin.QueryRow(context.Background(), `SELECT tenant_id, payload FROM events WHERE event_type = $1`,
		auth.TypePasswordReset).Scan(&ev.TenantID, &ev.Payload); err != nil {
		t.Fatal(err)
	}
	if err := mailer.Run(e.ctx(e.A), ev); err != nil {
		t.Fatal(err)
	}
	if n := rec.MessageCount(); n != 1 {
		t.Fatalf("messages after a redelivery: %d", n)
	}
	token := resetLink.FindStringSubmatch(rec.Messages[0].Text)[2]
	if status, code := e.reset(t, "a.test", token, nextPassword); status != 204 {
		t.Fatalf("the link that arrived must work: %d %s", status, code)
	}
}
