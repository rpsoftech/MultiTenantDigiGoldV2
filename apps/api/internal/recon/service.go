package recon

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/purchase/gateway"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/recon/recondb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenantconfig"
)

// Defaults.
const (
	// DefaultDelay is how long after midnight IST a day waits before it is reconciled, so late webhooks have landed.
	DefaultDelay = 2 * time.Hour
	// DefaultLookback is how many closed days a tick looks at, so a worker that was down catches up.
	DefaultLookback = 3
	// DefaultMaxLookups caps the payments looked up one by one because the gateway's list for the day did not hold them.
	DefaultMaxLookups = 200
	// DefaultGatewayTimeout caps one gateway call.
	DefaultGatewayTimeout = 30 * time.Second
	jobName               = "recon.daily"
	lookupChunk           = 500
)

// Credentials resolves a tenant's provider credentials. *tenantconfig.Service is one.
type Credentials interface {
	Resolve(ctx context.Context, kind tenantconfig.Kind) (tenantconfig.Resolved, error)
}

// Service runs and reads reconciliation reports. The read side needs only DB and Log; the job needs everything.
type Service struct {
	DB       *db.Pool
	Creds    Credentials
	Gateways *gateway.Registry
	Payments Payments
	Ledger   Ledger
	Vendor   Vendor
	Log      *slog.Logger
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
	// Delay, Lookback, MaxLookups and GatewayTimeout use the defaults when zero.
	Delay          time.Duration
	Lookback       int
	MaxLookups     int
	GatewayTimeout time.Duration
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) delay() time.Duration {
	if s.Delay > 0 {
		return s.Delay
	}
	return DefaultDelay
}

func (s *Service) lookback() int {
	if s.Lookback > 0 {
		return s.Lookback
	}
	return DefaultLookback
}

func (s *Service) maxLookups() int {
	if s.MaxLookups > 0 {
		return s.MaxLookups
	}
	return DefaultMaxLookups
}

func (s *Service) gatewayTimeout() time.Duration {
	if s.GatewayTimeout > 0 {
		return s.GatewayTimeout
	}
	return DefaultGatewayTimeout
}

// outcome is the result of one run before it is stored.
type outcome struct {
	Status, GatewayCheck, VendorCheck, Provider, FailureCode string
	Summary                                                  Summary
	Findings                                                 []Finding
}

// Stored is a report row as the job returns it.
type Stored struct {
	UUID    string
	Version int
	Status  string
}

// RunResult says what RunDay did.
type RunResult struct {
	Report Stored
	// Wrote is false when the outcome equals the latest version of the day: nothing was written.
	Wrote bool
	// Findings is the number of findings in the report (new or unchanged).
	Findings int
}

// RunDay reconciles one business day of the tenant in ctx and stores the result. Running it again for the same day
// is safe: when the outcome is the same as the latest version nothing is written, and when it differs (a late
// webhook landed, a failed run now works) a new version is added. Older versions are never touched.
func (s *Service) RunDay(ctx context.Context, tenantUUID string, day Day) (RunResult, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return RunResult{}, db.ErrNoTenant
	}
	ctx = db.WithActor(ctx, db.Actor{Kind: db.ActorSystem, Ref: jobName})
	from, to := day.Bounds()
	out, err := s.compute(ctx, day, from, to)
	if err != nil {
		return RunResult{}, err
	}
	res, err := s.store(ctx, tenantID, day, from, to, out)
	if err != nil {
		return RunResult{}, err
	}
	// Alerts carry the tenant's public uuid, the day, counts and short codes. Never a payload or a credential.
	// A failed gateway run still carries the vendor findings, so it can alert twice.
	if out.Status == StatusFailed {
		s.Log.ErrorContext(ctx, "ALERT reconciliation run failed", "tenant", tenantUUID, "day", day.String(), "code", out.FailureCode)
	}
	switch {
	case res.Wrote && out.Summary.Critical > 0:
		s.Log.ErrorContext(ctx, "ALERT reconciliation found critical mismatches", "tenant", tenantUUID, "day", day.String(),
			"critical", out.Summary.Critical, "findings", out.Summary.Findings, "report", res.Report.UUID, "version", res.Report.Version)
	case res.Wrote && out.Summary.Findings > 0:
		s.Log.WarnContext(ctx, "reconciliation found mismatches", "tenant", tenantUUID, "day", day.String(),
			"findings", out.Summary.Findings, "report", res.Report.UUID, "version", res.Report.Version)
	}
	return res, nil
}

func failed(code, provider string) outcome {
	return outcome{Status: StatusFailed, GatewayCheck: GatewayFailed, VendorCheck: VendorNotAvailable, Provider: provider, FailureCode: code}
}

// compute does both comparisons. The vendor one does not depend on the gateway: a shop without a gateway, or a day
// whose gateway run failed, still has its sales checked against the vendor orders.
func (s *Service) compute(ctx context.Context, day Day, from, to time.Time) (outcome, error) {
	out, err := s.compareGateway(ctx, from, to)
	if err != nil {
		return outcome{}, err
	}
	found, err := s.Vendor.Check(ctx, day, from, to)
	switch {
	case errors.Is(err, ErrNotAvailable):
		return out, nil
	case err != nil:
		return outcome{}, fmt.Errorf("recon: vendor check: %w", err)
	}
	out.VendorCheck = VendorChecked
	out.Findings = append(out.Findings, found...)
	out.Summary.Findings = len(out.Findings)
	for _, f := range found {
		if f.Severity == SevCritical {
			out.Summary.Critical++
		}
	}
	return out, nil
}

// compareGateway compares the gateway with our payments and the ledger. A tenant without payment credentials is a skipped report; a gateway that does not
// answer is a failed report. Anything else that goes wrong (the database, a cancelled context) is returned as an
// error: nothing is stored and the next tick tries again.
func (s *Service) compareGateway(ctx context.Context, from, to time.Time) (outcome, error) {
	r, err := s.Creds.Resolve(ctx, tenantconfig.KindPayment)
	if errors.Is(err, tenantconfig.ErrNotConfigured) {
		return outcome{Status: StatusSkipped, GatewayCheck: GatewayNone, VendorCheck: VendorNotAvailable}, nil
	}
	if err != nil {
		return outcome{}, fmt.Errorf("recon: resolve credentials: %w", err)
	}
	gw, ok := s.Gateways.Get(r.Provider)
	if !ok {
		return failed(FailProviderUnknown, r.Provider), nil
	}
	creds := gateway.Creds(r.Creds)
	provider := r.Provider

	gwCtx, cancel := context.WithTimeout(ctx, s.gatewayTimeout())
	listed, err := gw.ListPayments(gwCtx, creds, from, to)
	cancel()
	if err != nil {
		return s.gatewayFailure(ctx, err, provider)
	}

	ours, err := s.Payments.On(ctx, from, to)
	if err != nil {
		return outcome{}, fmt.Errorf("recon: read payments: %w", err)
	}
	ours = onlyProvider(ours, provider)
	credits, err := s.Ledger.OnlineCreditsOn(ctx, from, to)
	if err != nil {
		return outcome{}, fmt.Errorf("recon: read ledger: %w", err)
	}
	credits = creditsOf(credits, provider)
	// A credit of an earlier day that was reversed on this one is compared again: nothing else would look at it.
	reversed, err := s.Ledger.OnlineCreditsReversedIn(ctx, from, to)
	if err != nil {
		return outcome{}, fmt.Errorf("recon: read reversals: %w", err)
	}

	in := Input{Provider: provider, Gateway: map[string]gateway.Payment{}, Ours: map[string]Payment{}, Credits: map[string]Credit{}}
	for _, p := range listed {
		in.Gateway[p.ID] = p
	}
	for _, p := range ours {
		in.Ours[p.ProviderPaymentID] = p
	}
	for _, c := range credits {
		in.Credits[c.ProviderPaymentID] = c
	}

	// Our rows and credits for every payment of the day, wherever they were written (a webhook can land after midnight).
	idSet := map[string]struct{}{}
	for id := range in.Gateway {
		idSet[id] = struct{}{}
	}
	for id := range in.Ours {
		idSet[id] = struct{}{}
	}
	for id := range in.Credits {
		idSet[id] = struct{}{}
	}
	for _, c := range creditsOf(reversed, provider) {
		idSet[c.ProviderPaymentID] = struct{}{}
	}
	ids := make([]string, 0, len(idSet))
	for id := range idSet {
		ids = append(ids, id)
	}
	sortStrings(ids)
	for i := 0; i < len(ids); i += lookupChunk {
		chunk := ids[i:min(i+lookupChunk, len(ids))]
		rows, err := s.Payments.ByIDs(ctx, provider, chunk)
		if err != nil {
			return outcome{}, fmt.Errorf("recon: read payments by id: %w", err)
		}
		for _, p := range onlyProvider(rows, provider) {
			in.Ours[p.ProviderPaymentID] = p
		}
		ledgerKeys := make([]string, 0, len(chunk))
		for _, id := range chunk {
			ledgerKeys = append(ledgerKeys, purchase.LedgerKey(provider, id))
		}
		found, err := s.Ledger.OnlineCreditsByKeys(ctx, ledgerKeys)
		if err != nil {
			return outcome{}, fmt.Errorf("recon: read ledger by key: %w", err)
		}
		for _, c := range creditsOf(found, provider) {
			in.Credits[c.ProviderPaymentID] = c
		}
	}

	// A payment we credited that the gateway's list for the day does not hold is asked for by id: it may belong to
	// another day, or it may not exist. Failed and refunded rows are not asked for: they claim no credit.
	var lookups []string
	for id, p := range in.Ours {
		if _, listed := in.Gateway[id]; !listed && p.Status == "credited" {
			lookups = append(lookups, id)
		}
	}
	for id := range in.Credits {
		if _, listed := in.Gateway[id]; !listed {
			lookups = append(lookups, id)
		}
	}
	lookups = unique(lookups)
	if len(lookups) > s.maxLookups() {
		return failed(FailTooManyUnlisted, provider), nil
	}
	for _, id := range lookups {
		gwCtx, cancel := context.WithTimeout(ctx, s.gatewayTimeout())
		p, err := gw.FetchPayment(gwCtx, creds, id)
		cancel()
		switch {
		case err == nil:
			in.Gateway[id] = p
		case errors.Is(err, gateway.ErrNotFound):
			// The gateway does not know it: the comparison sees a credit with no payment behind it.
		default:
			return s.gatewayFailure(ctx, err, provider)
		}
	}

	findings := Compare(in)
	dayOurs, dayCredits := make([]Payment, 0, len(ours)), make([]Credit, 0, len(credits))
	dayOurs = append(dayOurs, ours...)
	dayCredits = append(dayCredits, credits...)
	out := outcome{Status: StatusCompleted, GatewayCheck: GatewayChecked, VendorCheck: VendorNotAvailable, Provider: provider,
		Findings: findings, Summary: Summarise(listed, dayOurs, dayCredits, findings)}

	return out, nil
}

// gatewayFailure turns a gateway error into a failed report, unless the run itself was cancelled.
func (s *Service) gatewayFailure(ctx context.Context, err error, provider string) (outcome, error) {
	if ctx.Err() != nil {
		return outcome{}, ctx.Err()
	}
	if errors.Is(err, gateway.ErrRejected) {
		return failed(FailGatewayRejected, provider), nil
	}
	return failed(FailGatewayUnavailable, provider), nil
}

func onlyProvider(in []Payment, provider string) []Payment {
	out := in[:0:0]
	for _, p := range in {
		if p.Provider == provider {
			out = append(out, p)
		}
	}
	return out
}

func creditsOf(in []Credit, provider string) []Credit {
	out := make([]Credit, 0, len(in))
	for _, c := range in {
		p, id, ok := purchase.ParseLedgerKey(c.Key)
		if !ok || p != provider {
			continue
		}
		c.ProviderPaymentID = id
		out = append(out, c)
	}
	return out
}

func unique(in []string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, v := range in {
		if _, ok := seen[v]; !ok {
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	sortStrings(out)
	return out
}

// fingerprint identifies the outcome. Two runs with the same fingerprint are the same report. It covers the day, the
// states, the provider, the summary and every finding, and nothing that changes between runs (ids, times).
func fingerprint(day Day, o outcome) string {
	b, _ := json.Marshal(struct {
		Day Day
		O   outcome
	}{day, o})
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func strp(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// store writes the outcome as the next version of the day, unless it equals the latest version.
func (s *Service) store(ctx context.Context, tenantID int64, day Day, from, to time.Time, o outcome) (RunResult, error) {
	fp := fingerprint(day, o)
	now := s.now()
	var res RunResult
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := recondb.New(tx)
		if err := q.LockReportDay(ctx, strconv.FormatInt(tenantID, 10)+":"+day.String()); err != nil {
			return err
		}
		version := int32(1)
		last, err := q.LatestReportForDay(ctx, recondb.LatestReportForDayParams{TenantID: tenantID, BusinessDate: day.Time()})
		switch {
		case err == nil:
			if last.Fingerprint == fp {
				res = RunResult{Report: Stored{UUID: last.Uuid, Version: int(last.Version), Status: last.Status}, Findings: int(last.FindingCount)}
				return nil
			}
			version = last.Version + 1
		case !errors.Is(err, pgx.ErrNoRows):
			return err
		}
		sm := o.Summary
		row, err := q.InsertReport(ctx, recondb.InsertReportParams{
			TenantID: tenantID, BusinessDate: day.Time(), Version: version, Status: o.Status, GatewayCheck: o.GatewayCheck,
			VendorCheck: o.VendorCheck, Provider: strp(o.Provider), WindowStart: from, WindowEnd: to,
			GatewayPayments: int32(sm.GatewayPayments), RecordedPayments: int32(sm.RecordedPayments), LedgerCredits: int32(sm.LedgerCredits),
			GatewayCapturedPaise: sm.GatewayCapturedPaise, LedgerCreditedPaise: sm.LedgerCreditedPaise,
			LedgerCreditedGoldMg: sm.GoldMg, LedgerCreditedSilverMg: sm.SilverMg,
			FindingCount: int32(len(o.Findings)), CriticalCount: int32(sm.Critical), FailureCode: strp(o.FailureCode),
			Fingerprint: fp, GeneratedAt: now,
		})
		if err != nil {
			return err
		}
		for _, f := range o.Findings {
			p := recondb.InsertFindingParams{TenantID: tenantID, ReportID: row.ID, FindingType: f.Type, Severity: f.Severity,
				Provider: f.Provider, ProviderPaymentID: f.ProviderPaymentID, PurchaseUuid: strp(f.PurchaseUUID),
				PaymentUuid: strp(f.PaymentUUID), TransactionUuid: strp(f.TransactionUUID),
				ExpectedPaise: f.ExpectedPaise, ActualPaise: f.ActualPaise, ExpectedMg: f.ExpectedMg, ActualMg: f.ActualMg, CreatedAt: now}
			if f.Metal != "" {
				p.Metal = recondb.NullMetalT{MetalT: recondb.MetalT(f.Metal), Valid: true}
			}
			if err := q.InsertFinding(ctx, p); err != nil {
				return err
			}
		}
		res = RunResult{Report: Stored{UUID: row.Uuid, Version: int(row.Version), Status: row.Status}, Wrote: true, Findings: len(o.Findings)}
		return nil
	})
	if err != nil {
		return RunResult{}, fmt.Errorf("recon: store report: %w", err)
	}
	return res, nil
}
