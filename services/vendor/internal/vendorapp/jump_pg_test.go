package vendorapp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestJumpLimitAtTheBoundary(t *testing.T) {
	l := JumpLimits{GoldBP: 500, SilverBP: 1000}
	for _, c := range []struct {
		metal      string
		last, next int64
		ok         bool
	}{
		{Gold, 7_000_000, 7_350_000, true},
		{Gold, 7_000_000, 7_350_001, false},
		{Gold, 7_000_000, 6_650_000, true},
		{Gold, 7_000_000, 6_649_999, false},
		{Silver, 90_000, 99_000, true},
		{Silver, 90_000, 99_001, false},
		{Silver, 90_000, 81_000, true},
		{Silver, 90_000, 80_999, false},
		// The largest rates there are do not overflow.
		{Gold, MaxRatePaiseG, MaxRatePaiseG, true},
		{Gold, MaxRatePaiseG, 1, false},
		{Gold, 1, MaxRatePaiseG, false},
	} {
		if got := l.check(c.metal, c.last, c.next) == nil; got != c.ok {
			t.Errorf("%s %d to %d: passes %v, want %v", c.metal, c.last, c.next, got, c.ok)
		}
	}
	// Unset limits are the defaults, never no limit.
	if (JumpLimits{}).check(Gold, 100_000, 105_001) == nil || (JumpLimits{}).check(Silver, 100_000, 110_001) == nil {
		t.Error("a service without settings is not guarded")
	}
	if (JumpLimits{}).check(Gold, 100_000, 105_000) != nil || (JumpLimits{}).check(Silver, 100_000, 110_000) != nil {
		t.Error("defaults refuse a change at the limit")
	}
}

func TestJumpSettings(t *testing.T) {
	load := func(gold, silver string) (Config, error) {
		env := map[string]string{"DATABASE_URL": "postgres://x", "VENDOR_SECRET_KEY": base64.StdEncoding.EncodeToString(make([]byte, 32)),
			"VENDOR_GOLD_MAX_JUMP_BP": gold, "VENDOR_SILVER_MAX_JUMP_BP": silver}
		return LoadConfig(func(k string) string { return env[k] })
	}
	if c, err := load("", ""); err != nil || c.Jump != (JumpLimits{GoldBP: 500, SilverBP: 1000}) {
		t.Fatalf("defaults: %+v %v", c.Jump, err)
	}
	if c, err := load(" 1 ", "5000"); err != nil || c.Jump != (JumpLimits{GoldBP: 1, SilverBP: 5000}) {
		t.Fatalf("set: %+v %v", c.Jump, err)
	}
	for _, bad := range []string{"0", "-1", "five", "5%", "2.5", "5001", "99999999999999999999"} {
		if _, err := load(bad, ""); err == nil || !strings.Contains(err.Error(), "VENDOR_GOLD_MAX_JUMP_BP") {
			t.Errorf("gold %q: %v", bad, err)
		}
		if _, err := load("", bad); err == nil || !strings.Contains(err.Error(), "VENDOR_SILVER_MAX_JUMP_BP") {
			t.Errorf("silver %q: %v", bad, err)
		}
	}
}

func TestPublishRateRefusesAJump(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	f := &fakeFwd{}
	h.svc.Forwarder = f
	h.svc.Jump = JumpLimits{GoldBP: 200, SilverBP: 300} // the settings are used, not the defaults
	// The first rate of each metal has nothing to compare with.
	old := time.Now().Add(-30 * 24 * time.Hour)
	for metal, p := range map[string]int64{Gold: 1_000_000, Silver: 100_000} {
		if _, _, err := h.svc.PublishRate(ctx, "op", metal, p, &old); err != nil {
			t.Fatalf("first %s: %v", metal, err)
		}
	}
	// The last rate counts however old it is.
	for _, c := range []struct {
		metal string
		p     int64
	}{{Gold, 1_020_001}, {Gold, 979_999}, {Silver, 103_001}, {Silver, 96_999}} {
		_, _, err := h.svc.PublishRate(ctx, "op", c.metal, c.p, nil)
		var jump *RateJumpError
		if !errors.As(err, &jump) || !errors.Is(err, ErrRateJump) || jump.RatePaiseG != c.p {
			t.Errorf("%s %d: %v", c.metal, c.p, err)
		}
	}
	if n := h.count("vendor_rates", "true"); n != 2 || len(f.got) != 2 || h.count("vendor_audit", "action = 'rate.publish'") != 2 {
		t.Fatalf("a refused rate had an effect: %d rows, %d forwarded", n, len(f.got))
	}
	for _, c := range []struct {
		metal string
		p     int64
	}{{Gold, 1_020_000}, {Silver, 97_000}} {
		if _, _, err := h.svc.PublishRate(ctx, "op", c.metal, c.p, nil); err != nil {
			t.Errorf("%s at the limit: %v", c.metal, err)
		}
	}
}

// Both rates are within the limit of the rate before them and too far from each other, so whichever comes second
// must be judged against the first and refused.
func TestJumpsAtOnceAreComparedWithTheLastRate(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.rate(Gold, 1_000_000)
	hold, err := h.admin.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = hold.Rollback(ctx) }()
	if _, err := hold.Exec(ctx, sqlText("AdvisoryLock"), "vendor_rate:"+Gold); err != nil {
		t.Fatal(err)
	}
	at := time.Now().Add(time.Second) // one as_of for both, so neither is the older one
	errs := make(chan error, 2)
	for _, p := range []int64{1_040_000, 960_000} {
		go func() {
			_, _, err := h.svc.PublishRate(ctx, "op", Gold, p, &at)
			errs <- err
		}()
	}
	// Release the lock once both publishers wait for it.
	for end := time.Now().Add(10 * time.Second); h.count("pg_locks", "locktype = 'advisory' AND NOT granted AND database = (SELECT oid FROM pg_database WHERE datname = current_database())") < 2; {
		if time.Now().After(end) {
			t.Fatal("the publishers never waited for the lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := hold.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	var stored, refused int
	for range 2 {
		switch err := <-errs; {
		case err == nil:
			stored++
		case errors.Is(err, ErrRateJump):
			refused++
		default:
			t.Fatal(err)
		}
	}
	if stored != 1 || refused != 1 || h.count("vendor_rates", "true") != 2 {
		t.Fatalf("stored %d, refused %d", stored, refused)
	}
}

func TestOperatorConfirmsAJump(t *testing.T) {
	h := newHarness(t)
	f := &fakeFwd{}
	h.svc.Forwarder = f
	h.rate(Gold, 7_000_000)

	r := h.opCall("POST", "/operator/api/rates", map[string]any{"metal": "gold", "rate_paise_g": 8_000_000}, nil)
	var refused struct {
		Error struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Metal   string `json:"metal"`
			Last    int64  `json:"last_rate_paise_g"`
			New     int64  `json:"rate_paise_g"`
			Limit   int64  `json:"limit_bp"`
		} `json:"error"`
	}
	r.json(t, &refused)
	if e := refused.Error; r.Status != http.StatusConflict || e.Code != "rate_jump" || e.Message == "" || e.Metal != Gold ||
		e.Last != 7_000_000 || e.New != 8_000_000 || e.Limit != 500 {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	if h.count("vendor_rates", "true") != 1 || len(f.got) != 1 {
		t.Fatal("the unconfirmed rate was stored or forwarded")
	}

	// Confirming waives the jump limit only.
	for _, c := range []struct {
		body map[string]any
		code string
	}{
		{map[string]any{"metal": "gold", "rate_paise_g": 0, "confirm": true}, "bad_rate"},
		{map[string]any{"metal": "gold", "rate_paise_g": MaxRatePaiseG + 1, "confirm": true}, "bad_rate"},
		{map[string]any{"metal": "gold", "rate_paise_g": 8_000_000, "confirm": true, "as_of": time.Now().Add(time.Hour)}, "bad_time"},
		{map[string]any{"metal": "gold", "rate_paise_g": 8_000_000, "confirm": true, "as_of": time.Now().Add(-time.Hour)}, "older_rate"},
	} {
		if r := h.opCall("POST", "/operator/api/rates", c.body, nil); r.code(t) != c.code {
			t.Errorf("%v: %d %s", c.body, r.Status, r.Body)
		}
	}

	r = h.opCall("POST", "/operator/api/rates", map[string]any{"metal": "gold", "rate_paise_g": 8_000_000, "confirm": true}, nil)
	if r.Status != http.StatusCreated || len(f.got) != 2 || f.got[1].RatePaiseG != 8_000_000 {
		t.Fatalf("confirmed: %d %s", r.Status, r.Body)
	}
	var detail []byte
	if err := h.admin.QueryRow(context.Background(),
		"SELECT detail FROM vendor_audit WHERE action = 'rate.publish' AND actor = 'operator'").Scan(&detail); err != nil {
		t.Fatal(err)
	}
	var d struct {
		Confirmed bool  `json:"confirmed_jump"`
		Rate      int64 `json:"rate_paise_g"`
		Last      int64 `json:"last_rate_paise_g"`
		Limit     int64 `json:"limit_bp"`
	}
	if err := json.Unmarshal(detail, &d); err != nil || !d.Confirmed || d.Rate != 8_000_000 || d.Last != 7_000_000 || d.Limit != 500 {
		t.Fatalf("audit %s %v", detail, err)
	}
	// A confirm flag on an ordinary rate is not recorded as a confirmed jump.
	if r := h.opCall("POST", "/operator/api/rates", map[string]any{"metal": "gold", "rate_paise_g": 8_000_100, "confirm": true}, nil); r.Status != http.StatusCreated {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	if n := h.count("vendor_audit", "detail->>'confirmed_jump' = 'true'"); n != 1 {
		t.Fatalf("confirmed audit rows: %d", n)
	}
	// The feed carries on from the confirmed rate.
	runner := &FeedRunner{Name: "test", Service: h.svc, Log: slog.New(slog.DiscardHandler)}
	runner.publish(context.Background(), FeedRate{Metal: Gold, RatePaiseG: 8_100_000})
	if got, err := h.svc.LatestRate(context.Background(), Gold); err != nil || got.RatePaiseG != 8_100_000 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestFeedJumpIsNotStoredForwardedOrRepeated(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	a := h.tenant("A", "active")
	f := &fakeFwd{}
	h.svc.Forwarder = f
	h.svc.RateMaxAge = time.Second
	logs := &syncBuffer{}
	r := &FeedRunner{Name: "test", Service: h.svc, Log: slog.New(slog.NewJSONHandler(logs, nil))}
	send := func(metal string, p int64) {
		t.Helper()
		// A jump does not make the connection a broken one.
		if !r.publish(ctx, FeedRate{Metal: metal, RatePaiseG: p}) {
			t.Fatalf("%s %d: the feed was counted as broken", metal, p)
		}
	}
	alerts := func() (out []string) {
		logs.mu.Lock()
		defer logs.mu.Unlock()
		for _, line := range strings.Split(logs.b.String(), "\n") {
			if !strings.Contains(line, `"msg":"ALERT `) {
				continue
			}
			var l struct {
				Level string `json:"level"`
				Metal string `json:"metal"`
				Rate  int64  `json:"rate_paise_g"`
				Last  int64  `json:"last_rate_paise_g"`
				Limit int64  `json:"limit_bp"`
			}
			if err := json.Unmarshal([]byte(line), &l); err != nil || l.Level != "ERROR" {
				t.Fatalf("%q %v", line, err)
			}
			out = append(out, strings.Join([]string{l.Metal, strconv.FormatInt(l.Rate, 10), strconv.FormatInt(l.Last, 10), strconv.FormatInt(l.Limit, 10)}, " "))
		}
		return out
	}

	send(Gold, 7_000_000)
	send(Silver, 90_000)
	for range 3 {
		send(Gold, 700_000)
		send(Silver, 900_000)
	}
	if got, want := strings.Join(alerts(), "; "), "gold 700000 7000000 500; silver 900000 90000 1000"; got != want {
		t.Fatalf("alerts %q, want %q", got, want)
	}
	latest, err := h.svc.LatestRate(ctx, Gold)
	if err != nil || latest.RatePaiseG != 7_000_000 || h.count("vendor_rates", "true") != 2 || len(f.got) != 2 {
		t.Fatalf("a refused rate was stored or forwarded: %+v, %d forwarded, %v", latest, len(f.got), err)
	}
	// Nothing new is published, so the rate gets old: nothing more reaches the rate service and orders stop.
	time.Sleep(1100 * time.Millisecond)
	send(Gold, 700_000)
	res := h.call(a, "POST", "/v1/orders", OrderRequest{Metal: Gold, QuantityMg: 5}, idem("key-jump-0001"))
	if res.Status != http.StatusServiceUnavailable || res.code(t) != "stale_rate" || len(f.got) != 2 {
		t.Fatalf("%d %s, %d forwarded", res.Status, res.Body, len(f.got))
	}
	// A good rate ends the outage, so the next jump is alerted again.
	send(Gold, 7_010_000)
	send(Gold, 700_000)
	send(Gold, 700_000)
	if got := alerts(); len(got) != 3 || got[2] != "gold 700000 7010000 500" || len(f.got) != 3 {
		t.Fatalf("alerts %v, %d forwarded", got, len(f.got))
	}
}
