package wiring

import (
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/config"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
)

// A reset link must never reach a log in production, and must show up on a staging server with no mail server.
func TestResetLinksReachTheLogOnlyOutsideProduction(t *testing.T) {
	logs := func(ps []notify.Provider) int {
		n := 0
		for _, p := range ps {
			if _, ok := p.(notify.LogProvider); ok {
				n++
			}
		}
		return n
	}
	np, err := newNotifyPartsWith(config.Config{}, quietLog, staticSource{})
	if err != nil {
		t.Fatal(err)
	}
	if got := passwordResetProviders(config.Config{Env: "production"}, np, quietLog); logs(got) != 0 || len(got) != 1 {
		t.Fatalf("production: %d providers, %d to the log", len(got), logs(got))
	}
	for _, env := range []string{"staging", ""} {
		got := passwordResetProviders(config.Config{Env: env}, np, quietLog)
		if len(got) != 2 || logs(got) != 1 {
			t.Fatalf("%q: %d providers, %d to the log", env, len(got), logs(got))
		}
		if _, ok := got[1].(notify.LogProvider); !ok {
			t.Fatalf("%q: the log provider must come last", env)
		}
	}
}
