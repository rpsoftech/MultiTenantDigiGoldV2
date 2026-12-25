package fraud

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
	"time"
)

var t0 = time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)

const (
	custA = "11111111-1111-4111-8111-111111111111"
	custB = "22222222-2222-4222-8222-222222222222"
	reqW  = "33333333-3333-4333-8333-333333333333"
)

func vs() VelocitySettings { return Defaults().Velocity }

func reasons(fs []Finding) []string {
	var out []string
	for _, f := range fs {
		out = append(out, f.ReasonCode)
	}
	return out
}

func TestVelocityTransactionCountBoundary(t *testing.T) {
	s := vs() // 10 per 60 minutes
	for _, c := range []struct {
		n    int64
		want bool
	}{{9, false}, {10, false}, {11, true}} {
		got := EvalVelocity(s, VelocityFacts{CustomerUUID: custA, Now: t0, TxnInWindow: c.n})
		if (len(got) == 1 && got[0].ReasonCode == ReasonTxnCount) != c.want {
			t.Errorf("%d movements: findings %v, want flagged=%v", c.n, reasons(got), c.want)
		}
	}
}

func TestVelocityDailyBuyBoundary(t *testing.T) {
	s := vs()
	if got := EvalVelocity(s, VelocityFacts{CustomerUUID: custA, Now: t0, BoughtToday: s.MaxDailyBuyPaise}); len(got) != 0 {
		t.Errorf("exactly at the limit must pass: %v", reasons(got))
	}
	got := EvalVelocity(s, VelocityFacts{CustomerUUID: custA, Now: t0, BoughtToday: s.MaxDailyBuyPaise + 1})
	if len(got) != 1 || got[0].ReasonCode != ReasonDailyBuy || got[0].Hold {
		t.Errorf("one paisa over must flag without a hold: %+v", got)
	}
}

func TestVelocityWithdrawalRequestsBoundaryAndHold(t *testing.T) {
	s := vs() // 3 a day
	f := VelocityFacts{CustomerUUID: custA, Now: t0, RequestUUID: reqW, WithdrawalRequestsToday: 3}
	if got := EvalVelocity(s, f); len(got) != 0 {
		t.Errorf("the third request of three is allowed: %v", reasons(got))
	}
	f.WithdrawalRequestsToday = 4
	got := EvalVelocity(s, f)
	if len(got) != 1 || got[0].ReasonCode != ReasonDailyWithdrawals || !got[0].Hold || got[0].Severity != SeverityHigh {
		t.Fatalf("fourth request: %+v", got)
	}
	s.HoldWithdrawals = false
	if got := EvalVelocity(s, f); len(got) != 1 || got[0].Hold {
		t.Errorf("hold must follow the setting: %+v", got)
	}
	// The scan has no request: it never raises a request rule.
	f.RequestUUID = ""
	if got := EvalVelocity(s, f); len(got) != 0 {
		t.Errorf("no request, no request rule: %v", reasons(got))
	}
}

func TestVelocityDisabled(t *testing.T) {
	s := vs()
	s.Enabled = false
	if got := EvalVelocity(s, VelocityFacts{Now: t0, TxnInWindow: 1000, BoughtToday: 1 << 40, RequestUUID: reqW, WithdrawalRequestsToday: 99}); len(got) != 0 {
		t.Errorf("disabled rule fired: %v", reasons(got))
	}
}

func TestVelocityKeysAreStableInsideAWindowAndChangeAfterIt(t *testing.T) {
	s := vs()
	key := func(now time.Time) string {
		got := EvalVelocity(s, VelocityFacts{CustomerUUID: custA, Now: now, TxnInWindow: 50})
		if len(got) != 1 {
			t.Fatalf("findings %v", got)
		}
		return got[0].DedupKey
	}
	start := time.Unix(t0.Unix()/3600*3600, 0).UTC() // a clock hour boundary: window 60 minutes
	if key(start) != key(start.Add(59*time.Minute)) {
		t.Error("two runs inside one window must share a key, or one burst raises many flags")
	}
	if key(start) == key(start.Add(60*time.Minute)) {
		t.Error("the next window must raise a new flag")
	}
}

func TestISTDayBoundary(t *testing.T) {
	// 18:30 UTC is midnight in India.
	before := time.Date(2026, 12, 21, 18, 29, 59, 0, time.UTC)
	after := time.Date(2026, 12, 21, 18, 30, 0, 0, time.UTC)
	if ISTDayStart(before) != time.Date(2026, 12, 20, 18, 30, 0, 0, time.UTC) {
		t.Errorf("before: %v", ISTDayStart(before))
	}
	if ISTDayStart(after) != time.Date(2026, 12, 21, 18, 30, 0, 0, time.UTC) {
		t.Errorf("after: %v", ISTDayStart(after))
	}
	s := vs()
	k := func(now time.Time) string {
		return EvalVelocity(s, VelocityFacts{CustomerUUID: custA, Now: now, BoughtToday: s.MaxDailyBuyPaise + 1})[0].DedupKey
	}
	if k(before) == k(after) {
		t.Error("the daily key must change at IST midnight")
	}
}

func TestUnusualLargeWithdrawalBoundary(t *testing.T) {
	s := Defaults().Withdrawal
	for _, c := range []struct {
		metal string
		qty   int64
		want  bool
	}{
		{"gold", s.GoldLargeMg, false}, {"gold", s.GoldLargeMg + 1, true},
		{"silver", s.SilverLargeMg, false}, {"silver", s.SilverLargeMg + 1, true},
		// The gold limit does not apply to silver.
		{"silver", s.GoldLargeMg + 1, false},
	} {
		got := EvalUnusualWithdrawal(s, WithdrawalFacts{CustomerUUID: custA, RequestUUID: reqW, Metal: c.metal, QuantityMg: c.qty})
		if (len(got) == 1 && got[0].ReasonCode == ReasonLargeWithdrawal) != c.want {
			t.Errorf("%s %d mg: %v, want flagged=%v", c.metal, c.qty, reasons(got), c.want)
		}
		if c.want && (!got[0].Hold || got[0].Severity != SeverityHigh) {
			t.Errorf("large request must hold by default: %+v", got[0])
		}
	}
}

func TestUnusualRecentBuyCashoutBoundary(t *testing.T) {
	s := Defaults().Withdrawal // 80 percent
	check := func(qty, bought int64) bool {
		for _, f := range EvalUnusualWithdrawal(s, WithdrawalFacts{CustomerUUID: custA, RequestUUID: reqW, Metal: "gold", QuantityMg: qty, BoughtMg: bought}) {
			if f.ReasonCode == ReasonRecentBuyCashout {
				return true
			}
		}
		return false
	}
	if !check(8000, 10_000) {
		t.Error("exactly 80 percent must flag")
	}
	if check(7999, 10_000) {
		t.Error("79.99 percent must pass")
	}
	if check(5000, 0) {
		t.Error("no recent buy, no cash out signal")
	}
	s.Hold = false
	got := EvalUnusualWithdrawal(s, WithdrawalFacts{CustomerUUID: custA, RequestUUID: reqW, Metal: "gold", QuantityMg: 9000, BoughtMg: 10_000})
	if len(got) != 1 || got[0].Hold {
		t.Errorf("hold must follow the setting: %+v", got)
	}
	s.Enabled = false
	if got := EvalUnusualWithdrawal(s, WithdrawalFacts{Metal: "gold", QuantityMg: 1 << 33, BoughtMg: 1}); len(got) != 0 {
		t.Errorf("disabled rule fired: %v", reasons(got))
	}
}

func TestDuplicatesOneFindingPerKindAndKeyIgnoresOrder(t *testing.T) {
	s := Defaults().Duplicates
	got := EvalDuplicates(s, []DuplicatePair{{NewerUUID: custB, OtherUUID: custA, SameKYC: true, SameEmail: true}})
	if len(got) != 2 || got[0].ReasonCode != ReasonDuplicateKYC || got[0].Severity != SeverityHigh || got[1].ReasonCode != ReasonSharedEmail {
		t.Fatalf("findings %+v", got)
	}
	swapped := EvalDuplicates(s, []DuplicatePair{{NewerUUID: custA, OtherUUID: custB, SameKYC: true, SameEmail: true}})
	if got[0].DedupKey != swapped[0].DedupKey || got[1].DedupKey != swapped[1].DedupKey {
		t.Error("the same pair must give the same keys whichever customer is newer")
	}
	for _, f := range got {
		if f.Hold {
			t.Error("an account is not a request: no hold")
		}
	}
	if len(EvalDuplicates(s, []DuplicatePair{{NewerUUID: custA, OtherUUID: custA, SameKYC: true}})) != 0 {
		t.Error("a customer is not a duplicate of themselves")
	}
	if len(EvalDuplicates(s, []DuplicatePair{{NewerUUID: custA, OtherUUID: custB}})) != 0 {
		t.Error("no shared identifier, no flag")
	}
	s.Enabled = false
	if len(EvalDuplicates(s, []DuplicatePair{{NewerUUID: custB, OtherUUID: custA, SameKYC: true}})) != 0 {
		t.Error("disabled rule fired")
	}
}

// No finding carries a phone number, an e-mail address or a KYC value: only counts, limits, the metal and public uuids.
func TestFindingInputsHoldNoPersonalData(t *testing.T) {
	st := Defaults()
	var all []Finding
	all = append(all, EvalVelocity(st.Velocity, VelocityFacts{CustomerUUID: custA, Now: t0, TxnInWindow: 99, BoughtToday: 1 << 40, RequestUUID: reqW, WithdrawalRequestsToday: 99})...)
	all = append(all, EvalUnusualWithdrawal(st.Withdrawal, WithdrawalFacts{CustomerUUID: custA, RequestUUID: reqW, Metal: "gold", QuantityMg: 1 << 30, BoughtMg: 1 << 30})...)
	all = append(all, EvalDuplicates(st.Duplicates, []DuplicatePair{{NewerUUID: custB, OtherUUID: custA, SameKYC: true, SameContact: true, SameEmail: true}})...)
	if len(all) < 6 {
		t.Fatalf("expected every rule to fire, got %v", reasons(all))
	}
	uuid := regexp.MustCompile(`[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}`)
	for _, f := range all {
		raw, _ := json.Marshal(f.Inputs)
		text := uuid.ReplaceAllString(string(raw), "<uuid>")
		for _, bad := range []string{"@", "phone", "email", "pan", "aadhaar", "xxxxxx"} {
			if strings.Contains(strings.ToLower(text), bad) {
				t.Errorf("%s inputs mention %q: %s", f.ReasonCode, bad, raw)
			}
		}
		// Ten digit numbers (a phone) and four digit runs from a masked ID never appear, large amounts aside.
		if regexp.MustCompile(`"[^"]*":"[^"<]*\d{4}`).MatchString(text) {
			t.Errorf("%s inputs hold a string with digits: %s", f.ReasonCode, raw)
		}
	}
}

func TestDefaultsAreValidAndLimitsAreChecked(t *testing.T) {
	if err := Defaults().Validate(); err != nil {
		t.Fatalf("defaults: %v", err)
	}
	for name, mut := range map[string]func(*Settings){
		"window zero":            func(s *Settings) { s.Velocity.WindowMinutes = 0 },
		"window too long":        func(s *Settings) { s.Velocity.WindowMinutes = 1441 },
		"no transactions":        func(s *Settings) { s.Velocity.MaxTransactions = 0 },
		"no daily buy":           func(s *Settings) { s.Velocity.MaxDailyBuyPaise = 0 },
		"no daily requests":      func(s *Settings) { s.Velocity.MaxDailyWithdrawalRequests = 0 },
		"gold limit negative":    func(s *Settings) { s.Withdrawal.GoldLargeMg = -1 },
		"silver limit too large": func(s *Settings) { s.Withdrawal.SilverLargeMg = 10_000_000_001 },
		"percent over 100":       func(s *Settings) { s.Withdrawal.RecentBuyPercent = 101 },
		"percent zero":           func(s *Settings) { s.Withdrawal.RecentBuyPercent = 0 },
		"hours zero":             func(s *Settings) { s.Withdrawal.RecentBuyHours = 0 },
		"lookback zero":          func(s *Settings) { s.Duplicates.LookbackHours = 0 },
	} {
		s := Defaults()
		mut(&s)
		if err := s.Validate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	s := Defaults()
	s.Velocity.MaxTransactions = 1
	s.Withdrawal.RecentBuyPercent = 100
	if err := s.Validate(); err != nil {
		t.Errorf("the edges are allowed: %v", err)
	}
}

func TestValidUUID(t *testing.T) {
	if !validUUID(custA) || validUUID("") || validUUID(custA+"x") || validUUID(strings.Replace(custA, "1", "g", 1)) {
		t.Error("validUUID")
	}
}

// quantity*100 and bought*percent are compared as 128 bit numbers: values near the top of int64 must not wrap round
// and give the wrong answer.
func TestRecentBuyComparisonNeverOverflows(t *testing.T) {
	const max = int64(1<<63 - 1)
	for _, c := range []struct {
		name        string
		qty, bought int64
		percent     int
		want        bool
	}{
		{"exact", 8000, 10_000, 80, true},
		{"one below", 7999, 10_000, 80, false},
		{"huge quantity, small purchase", max, 1, 80, true},
		{"huge purchase, small quantity", 1, max, 80, false},
		{"both huge, equal", max, max, 100, true},
		{"both huge, a little less", max - 1, max, 100, false},
		// max*100 wraps to a negative number in int64: the old product said "no" here.
		{"quantity product wraps", max/2 + 1, max, 50, true},
		{"bought product wraps negative", max, max/2 + 1, 100, true},
	} {
		if got := atLeastPercent(c.qty, c.bought, c.percent); got != c.want {
			t.Errorf("%s: atLeastPercent(%d, %d, %d) = %v, want %v", c.name, c.qty, c.bought, c.percent, got, c.want)
		}
	}
	s := Defaults().Withdrawal
	got := EvalUnusualWithdrawal(s, WithdrawalFacts{CustomerUUID: custA, RequestUUID: reqW, Metal: "gold", QuantityMg: max, BoughtMg: max})
	found := false
	for _, f := range got {
		found = found || f.ReasonCode == ReasonRecentBuyCashout
	}
	if !found {
		t.Errorf("a withdrawal of everything just bought must flag at any size: %v", reasons(got))
	}
}
