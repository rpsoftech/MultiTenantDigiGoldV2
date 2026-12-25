package fraud

import (
	"fmt"
	"math/bits"
	"sort"
	"time"
)

// Rule names, as stored on a flag.
const (
	RuleVelocity          = "velocity"
	RuleDuplicateAccount  = "duplicate_account"
	RuleUnusualWithdrawal = "unusual_withdrawal"
)

// Rule versions. Raise one when a rule's logic changes: a flag keeps the version that raised it.
const (
	VersionVelocity          = 1
	VersionDuplicateAccount  = 2
	VersionUnusualWithdrawal = 1
)

// Severities.
const (
	SeverityLow    = "low"
	SeverityMedium = "medium"
	SeverityHigh   = "high"
)

// Reason codes. They are the stable names a tenant can filter on and an integration can match.
const (
	ReasonTxnCount         = "velocity_txn_count"
	ReasonDailyBuy         = "velocity_daily_buy"
	ReasonDailyWithdrawals = "velocity_withdrawal_requests"
	ReasonDuplicateKYC     = "duplicate_kyc"
	ReasonSharedContact    = "duplicate_shared_contact"
	ReasonSharedEmail      = "duplicate_shared_email"
	ReasonLargeWithdrawal  = "withdrawal_large"
	ReasonRecentBuyCashout = "withdrawal_recent_buy"
)

// ist is Asia/Kolkata. Day limits are counted in IST days.
var ist = time.FixedZone("IST", 5*3600+1800)

// ISTDayStart is the start of the IST day that contains t.
func ISTDayStart(t time.Time) time.Time {
	l := t.In(ist)
	return time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, ist).UTC()
}

// Finding is what a rule concludes. It is a value: no database, no clock, no randomness.
type Finding struct {
	Rule        string
	ReasonCode  string
	RuleVersion int
	Severity    string
	// DedupKey makes the same facts raise one flag. It holds public uuids and day or window numbers, nothing else.
	DedupKey string
	// Hold asks for a hold on the subject (a withdrawal request). Only the rules that may hold set it.
	Hold bool
	// Inputs is the summary of what the rule looked at: counts, limits and public uuids. No contact or KYC values.
	Inputs map[string]any
}

// VelocityFacts are the counts the velocity rules need.
type VelocityFacts struct {
	CustomerUUID string
	Now          time.Time
	// TxnInWindow counts money movements in the last WindowMinutes, up to Now.
	TxnInWindow int64
	// BoughtToday is what the customer bought since the start of the IST day, in paise.
	BoughtToday int64
	// WithdrawalRequestsToday counts redemption requests since the start of the IST day, the new one included.
	WithdrawalRequestsToday int64
	// RequestUUID is the redemption request that is being judged, or empty for the periodic scan.
	RequestUUID string
}

// EvalVelocity applies the limits to the facts. A limit is exceeded when the count is above it; a count equal to the
// limit passes. Without a RequestUUID only the rules that need no request are applied.
func EvalVelocity(s VelocitySettings, f VelocityFacts) []Finding {
	if !s.Enabled {
		return nil
	}
	var out []Finding
	if f.TxnInWindow > int64(s.MaxTransactions) {
		bucket := f.Now.Unix() / int64(s.WindowMinutes*60)
		out = append(out, Finding{Rule: RuleVelocity, ReasonCode: ReasonTxnCount, RuleVersion: VersionVelocity, Severity: SeverityMedium,
			DedupKey: fmt.Sprintf("velocity:%s:%s:%d:%d", ReasonTxnCount, f.CustomerUUID, s.WindowMinutes, bucket),
			Inputs:   map[string]any{"transactions": f.TxnInWindow, "limit": s.MaxTransactions, "window_minutes": s.WindowMinutes}})
	}
	if f.BoughtToday > s.MaxDailyBuyPaise {
		out = append(out, Finding{Rule: RuleVelocity, ReasonCode: ReasonDailyBuy, RuleVersion: VersionVelocity, Severity: SeverityMedium,
			DedupKey: fmt.Sprintf("velocity:%s:%s:%s", ReasonDailyBuy, f.CustomerUUID, ISTDayStart(f.Now).In(ist).Format("2006-01-02")),
			Inputs:   map[string]any{"bought_paise": f.BoughtToday, "limit_paise": s.MaxDailyBuyPaise}})
	}
	if f.RequestUUID != "" && f.WithdrawalRequestsToday > int64(s.MaxDailyWithdrawalRequests) {
		out = append(out, Finding{Rule: RuleVelocity, ReasonCode: ReasonDailyWithdrawals, RuleVersion: VersionVelocity, Severity: SeverityHigh,
			DedupKey: fmt.Sprintf("velocity:%s:%s", ReasonDailyWithdrawals, f.RequestUUID), Hold: s.HoldWithdrawals,
			Inputs: map[string]any{"requests_today": f.WithdrawalRequestsToday, "limit": s.MaxDailyWithdrawalRequests, "request_uuid": f.RequestUUID}})
	}
	return out
}

// WithdrawalFacts are what the unusual withdrawal rules need.
type WithdrawalFacts struct {
	CustomerUUID string
	RequestUUID  string
	Metal        string
	QuantityMg   int64
	// BoughtMg is the metal the customer bought in the last RecentBuyHours.
	BoughtMg int64
}

// EvalUnusualWithdrawal judges one redemption request. A request exactly at a limit is not unusual.
func EvalUnusualWithdrawal(s WithdrawalSettings, f WithdrawalFacts) []Finding {
	if !s.Enabled {
		return nil
	}
	var out []Finding
	limit := s.GoldLargeMg
	if f.Metal == "silver" {
		limit = s.SilverLargeMg
	}
	if f.QuantityMg > limit {
		out = append(out, Finding{Rule: RuleUnusualWithdrawal, ReasonCode: ReasonLargeWithdrawal, RuleVersion: VersionUnusualWithdrawal,
			Severity: SeverityHigh, Hold: s.Hold, DedupKey: fmt.Sprintf("unusual:%s:%s", ReasonLargeWithdrawal, f.RequestUUID),
			Inputs: map[string]any{"metal": f.Metal, "quantity_mg": f.QuantityMg, "limit_mg": limit, "request_uuid": f.RequestUUID}})
	}
	// Whole numbers only: quantity * 100 >= bought * percent, with no division.
	if f.BoughtMg > 0 && atLeastPercent(f.QuantityMg, f.BoughtMg, s.RecentBuyPercent) {
		out = append(out, Finding{Rule: RuleUnusualWithdrawal, ReasonCode: ReasonRecentBuyCashout, RuleVersion: VersionUnusualWithdrawal,
			Severity: SeverityMedium, Hold: s.Hold, DedupKey: fmt.Sprintf("unusual:%s:%s", ReasonRecentBuyCashout, f.RequestUUID),
			Inputs: map[string]any{"metal": f.Metal, "quantity_mg": f.QuantityMg, "bought_mg": f.BoughtMg, "hours": s.RecentBuyHours,
				"percent": s.RecentBuyPercent, "request_uuid": f.RequestUUID}})
	}
	return out
}

// atLeastPercent reports quantity*100 >= bought*percent. Both sides are compared as 128 bit numbers, so no pair of
// int64 values can overflow. A negative value is never at least anything, it cannot be a quantity of metal.
func atLeastPercent(quantity, bought int64, percent int) bool {
	if quantity < 0 || bought < 0 || percent < 0 {
		return false
	}
	lhsHi, lhsLo := bits.Mul64(uint64(quantity), 100)
	rhsHi, rhsLo := bits.Mul64(uint64(bought), uint64(percent))
	if lhsHi != rhsHi {
		return lhsHi > rhsHi
	}
	return lhsLo >= rhsLo
}

// DuplicatePair is two customers of the same tenant that share something. NewerUUID is the one that joined later.
type DuplicatePair struct {
	NewerUUID, OtherUUID            string
	SameKYC, SameContact, SameEmail bool
}

// EvalDuplicates turns pairs into findings, one per kind of match. A key does not depend on which of the two is
// newer, so the same pair never raises a second flag. It makes no hold: an account is not a request.
func EvalDuplicates(s DuplicateSettings, pairs []DuplicatePair) []Finding {
	if !s.Enabled {
		return nil
	}
	var out []Finding
	for _, p := range pairs {
		if p.NewerUUID == "" || p.OtherUUID == "" || p.NewerUUID == p.OtherUUID {
			continue
		}
		a, b := p.NewerUUID, p.OtherUUID
		ids := []string{a, b}
		sort.Strings(ids)
		add := func(reason, severity string) {
			out = append(out, Finding{Rule: RuleDuplicateAccount, ReasonCode: reason, RuleVersion: VersionDuplicateAccount, Severity: severity,
				DedupKey: fmt.Sprintf("duplicate:%s:%s:%s", reason, ids[0], ids[1]),
				Inputs:   map[string]any{"customer_uuid": a, "other_customer_uuid": b}})
		}
		if p.SameKYC {
			add(ReasonDuplicateKYC, SeverityHigh)
		}
		if p.SameContact {
			add(ReasonSharedContact, SeverityMedium)
		}
		if p.SameEmail {
			add(ReasonSharedEmail, SeverityMedium)
		}
	}
	return out
}

func validUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i, r := range s {
		switch {
		case i == 8 || i == 13 || i == 18 || i == 23:
			if r != '-' {
				return false
			}
		case !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F'):
			return false
		}
	}
	return true
}
