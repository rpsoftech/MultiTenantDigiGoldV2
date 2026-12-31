package config

import (
	"strings"
	"testing"
	"time"
)

func TestRateMaxAgeSetting(t *testing.T) {
	load := func(v string) (Config, error) {
		set := map[string]string{"DATABASE_URL": "postgres://x@localhost/x", "RATE_MAX_AGE_SECONDS": v}
		return LoadFrom(func(k string) (string, bool) { x, ok := set[k]; return x, ok })
	}
	for v, want := range map[string]time.Duration{"": 30 * time.Second, "90": 90 * time.Second, " 5 ": 5 * time.Second} {
		if cfg, err := load(v); err != nil || cfg.RateMaxAge != want {
			t.Errorf("%q: got %v %v, want %v", v, cfg.RateMaxAge, err, want)
		}
	}
	for _, v := range []string{"0", "-1", "30s", "1.5", "abc", " "} {
		if _, err := load(v); err == nil || !strings.Contains(err.Error(), "RATE_MAX_AGE_SECONDS") {
			t.Errorf("%q: got %v, want a start error that names the setting", v, err)
		}
	}
}
