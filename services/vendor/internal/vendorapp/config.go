package vendorapp

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Config is read from the environment. A bad value stops the service: a silent default would hide a typo in a
// setting that guards money.
type Config struct {
	DatabaseURL      string
	DatabaseRole     string
	HTTPAddr         string
	SecretKey        string // base64, 32 bytes: encrypts API secrets at rest
	ReplayWindow     time.Duration
	RateMaxAge       time.Duration
	OperatorUser     string
	OperatorPassword string // empty turns the operator panel off
	RatesURL         string // empty turns forwarding off
	RatesToken       string
	RateFeedName     string   // VENDOR_RATE_FEED, the adapter that sends rates by itself
	RateFeed         RateFeed // nil when no feed is named: rates are only typed
	Jump             JumpLimits
}

// LoadConfig reads and checks the environment.
func LoadConfig(get func(string) string) (Config, error) {
	def := func(k, d string) string {
		if v := strings.TrimSpace(get(k)); v != "" {
			return v
		}
		return d
	}
	secs := func(k, d string) (time.Duration, error) {
		n, err := strconv.Atoi(def(k, d))
		if err != nil || n <= 0 {
			return 0, fmt.Errorf("%s: want a positive whole number of seconds, got %q", k, get(k))
		}
		return time.Duration(n) * time.Second, nil
	}
	c := Config{
		DatabaseURL: get("DATABASE_URL"), DatabaseRole: def("VENDOR_DB_ROLE", "digigold_app"),
		HTTPAddr: def("VENDOR_HTTP_ADDR", ":8082"), SecretKey: get("VENDOR_SECRET_KEY"),
		OperatorUser: def("VENDOR_OPERATOR_USER", "operator"), OperatorPassword: get("VENDOR_OPERATOR_PASSWORD"),
		RatesURL: strings.TrimRight(get("VENDOR_RATES_URL"), "/"), RatesToken: get("VENDOR_RATES_TOKEN"),
	}
	if c.DatabaseURL == "" {
		return c, fmt.Errorf("DATABASE_URL is required")
	}
	if _, err := NewSecretBox(c.SecretKey); err != nil {
		return c, fmt.Errorf("VENDOR_SECRET_KEY: %w", err)
	}
	var err error
	c.RateFeedName = strings.ToLower(def("VENDOR_RATE_FEED", ""))
	if c.RateFeed, err = NewRateFeed(c.RateFeedName, strings.ToLower(def("APP_ENV", ""))); err != nil {
		return c, err
	}
	if c.ReplayWindow, err = secs("VENDOR_REPLAY_WINDOW_SECONDS", "300"); err != nil {
		return c, err
	}
	if c.RateMaxAge, err = secs("VENDOR_RATE_MAX_AGE_SECONDS", "300"); err != nil {
		return c, err
	}
	if c.Jump.GoldBP, err = parseJumpBP("VENDOR_GOLD_MAX_JUMP_BP", def("VENDOR_GOLD_MAX_JUMP_BP", strconv.Itoa(DefaultGoldMaxJumpBP))); err != nil {
		return c, err
	}
	if c.Jump.SilverBP, err = parseJumpBP("VENDOR_SILVER_MAX_JUMP_BP", def("VENDOR_SILVER_MAX_JUMP_BP", strconv.Itoa(DefaultSilverMaxJumpBP))); err != nil {
		return c, err
	}
	if c.RatesURL != "" && c.RatesToken == "" {
		return c, fmt.Errorf("VENDOR_RATES_TOKEN is required when VENDOR_RATES_URL is set")
	}
	if c.OperatorPassword != "" && len(c.OperatorPassword) < 12 {
		return c, fmt.Errorf("VENDOR_OPERATOR_PASSWORD must be at least 12 characters")
	}
	return c, nil
}
