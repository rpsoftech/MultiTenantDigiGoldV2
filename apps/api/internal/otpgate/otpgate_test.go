package otpgate

import (
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
)

func TestCheck(t *testing.T) {
	secret := []byte("0123456789abcdef0123456789abcdef")
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	hash := auth.HashOTP(secret, 7, "scope:a", "123456")
	exp := now.Add(time.Minute)
	cases := []struct {
		name     string
		tenant   int64
		scope    string
		entered  string
		attempts int16
		now      time.Time
		want     Verdict
	}{
		{"ok", 7, "scope:a", "123456", 0, now, Accepted},
		{"wrong code", 7, "scope:a", "654321", 0, now, Wrong},
		{"other scope", 7, "scope:b", "123456", 0, now, Wrong},
		{"other tenant", 8, "scope:a", "123456", 0, now, Wrong},
		{"expired", 7, "scope:a", "123456", 0, exp, Expired},
		{"expired later", 7, "scope:a", "123456", 0, exp.Add(time.Hour), Expired},
		{"locked even if right", 7, "scope:a", "123456", 5, now, Locked},
		{"last attempt left", 7, "scope:a", "123456", 4, now, Accepted},
	}
	for _, c := range cases {
		if got := Check(secret, c.tenant, c.scope, c.entered, hash, c.attempts, 5, c.now, exp); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
	if got := Check([]byte("another secret another secret 12"), 7, "scope:a", "123456", hash, 0, 0, now, exp); got != Wrong {
		t.Errorf("other secret: got %v", got)
	}
}

func TestExhausted(t *testing.T) {
	if Exhausted(3, 5) || !Exhausted(4, 5) || !Exhausted(4, 0) || Exhausted(0, 0) {
		t.Fatal("unexpected")
	}
}
