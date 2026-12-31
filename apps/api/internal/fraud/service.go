// Package fraud flags risky behaviour for the tenant to review.
//
// Checks are rules: plain functions that turn facts into findings (rules.go). They never touch money. A finding
// becomes a flag, one append-only decision row and an outbox event, all in one transaction. Only a finding that is
// about a redemption request (too many requests in a day, an unusually large or fresh-money request) may also put
// that request on hold: staff cannot accept or complete it until a person resolves the flag. A hold moves no metal
// and no money, and nothing here ever reverses anything: the ledger is written by the ledger module alone.
//
// Everything is tenant scoped. Facts are read inside the tenant's transaction, the duplicate scan joins customers of
// one tenant only, and no flag, setting or decision of one tenant is visible to another.
//
// A failure of a check never breaks a request: the withdrawal gate runs in a savepoint and a failing check is
// logged and skipped. See docs/fraud.md.
package fraud

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/fraud/frauddb"
)

// Event types and the version of their payload contract (docs/events.md).
const (
	EventRaised   = "fraud.flag.raised"
	EventResolved = "fraud.flag.resolved"
	EventVersion  = 1
)

// Flag states and holds.
const (
	StatusOpen      = "open"
	StatusDismissed = "dismissed"
	StatusConfirmed = "confirmed"

	HoldNone     = "none"
	HoldHeld     = "held"
	HoldReleased = "released"
	HoldBlocked  = "blocked"
)

// Errors a caller maps to client answers.
var (
	ErrNotFound        = errors.New("fraud: not found")
	ErrBadInput        = errors.New("fraud: bad input")
	ErrAlreadyResolved = errors.New("fraud: flag is already resolved")
)

// Publisher announces saved events after their transaction committed. events.Bus is one.
type Publisher interface {
	Publish(ctx context.Context, refs ...events.Ref) error
}

// Requests is the owner of the redemption requests a flag can hold. withdrawal.Service implements it. Without one a
// decision changes the flag only.
type Requests interface {
	// PrepareRelease readies the release of a held request before the decision's transaction. apply runs in it once the
	// flag is dismissed, finish after it, always, and says whether it committed.
	PrepareRelease(ctx context.Context, requestUUID string) (apply func(context.Context, pgx.Tx) error, finish func(context.Context, bool), err error)
	// Block runs in the transaction that confirmed a flag. It returns the events to publish after the commit.
	Block(ctx context.Context, tx pgx.Tx, requestUUID string) ([]events.Ref, error)
	// CloseUnreviewed closes those of the undecided requests that waited too long. It returns the events to publish
	// after the commit.
	CloseUnreviewed(ctx context.Context, tx pgx.Tx, requestUUIDs []string) ([]events.Ref, error)
}

// Service runs the checks and the review.
type Service struct {
	Pool *db.Pool
	// Requests is told what a person decided about a held request, and closes the ones nobody decided.
	Requests Requests
	// Bus publishes saved events after the commit. A failure costs nothing: the recovery job republishes them.
	Bus Publisher
	Log *slog.Logger
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
	// ScanBatch is how many rows one query of the scan reads. The scan pages until a query returns fewer. Zero means
	// 1000.
	ScanBatch int
}

func (s *Service) scanBatch() int32 {
	if s.ScanBatch > 0 {
		return int32(s.ScanBatch)
	}
	return defaultScanBatch
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

// Publish announces events after their transaction committed.
func (s *Service) Publish(ctx context.Context, refs ...events.Ref) {
	if s == nil || s.Bus == nil || len(refs) == 0 {
		return
	}
	_ = s.Bus.Publish(context.WithoutCancel(ctx), refs...)
}

// RaisedPayload is the payload of fraud.flag.raised, version 1. It names things by public uuid and carries no contact
// detail, KYC value or amount of money.
type RaisedPayload struct {
	FlagUUID     string    `json:"flag_uuid"`
	Rule         string    `json:"rule"`
	ReasonCode   string    `json:"reason"`
	RuleVersion  int       `json:"rule_version"`
	Severity     string    `json:"severity"`
	CustomerUUID string    `json:"customer_uuid,omitempty"`
	SubjectUUID  string    `json:"subject_uuid,omitempty"`
	Hold         bool      `json:"hold"`
	RaisedAt     time.Time `json:"raised_at"`
}

// ResolvedPayload is the payload of fraud.flag.resolved, version 1.
type ResolvedPayload struct {
	FlagUUID    string    `json:"flag_uuid"`
	Rule        string    `json:"rule"`
	ReasonCode  string    `json:"reason"`
	Resolution  string    `json:"resolution"`
	Hold        string    `json:"hold"`
	SubjectUUID string    `json:"subject_uuid,omitempty"`
	ResolvedAt  time.Time `json:"resolved_at"`
}

// current is the tenant's limits and their version (0 for the defaults).
func current(ctx context.Context, tx pgx.Tx, tenantID int64) (Settings, int32, error) {
	row, err := frauddb.New(tx).LatestSettings(ctx, tenantID)
	if errors.Is(err, pgx.ErrNoRows) {
		return Defaults(), 0, nil
	}
	if err != nil {
		return Settings{}, 0, err
	}
	st := Defaults() // fields a version predates keep their default
	if err := json.Unmarshal(row.Settings, &st); err != nil {
		return Settings{}, 0, fmt.Errorf("fraud: settings v%d: %w", row.Version, err)
	}
	return st, row.Version, nil
}

type subject struct {
	customerID   *int64
	customerUUID string
	requestUUID  string // the withdrawal request a hold applies to
}

// raise saves one finding as a flag, a decision row and an event. It returns no ref when the same facts were already
// flagged: running a rule twice over the same facts raises one flag.
func (s *Service) raise(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time, settingsVersion int32, sub subject, f Finding) (*events.Ref, error) {
	q := frauddb.New(tx)
	detail, err := json.Marshal(f.Inputs)
	if err != nil {
		return nil, err
	}
	hold := HoldNone
	var subjectUUID *string
	if f.Hold && sub.requestUUID != "" {
		hold = HoldHeld
		subjectUUID = &sub.requestUUID
	}
	row, err := q.InsertFlag(ctx, frauddb.InsertFlagParams{TenantID: tenantID, CustomerID: sub.customerID, Rule: f.Rule, Severity: f.Severity,
		ReasonCode: f.ReasonCode, RuleVersion: int32(f.RuleVersion), SettingsVersion: settingsVersion, DedupKey: f.DedupKey,
		Detail: detail, SubjectUuid: subjectUUID, Hold: hold, Now: now})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil // already flagged
	}
	if err != nil {
		return nil, fmt.Errorf("fraud: insert flag: %w", err)
	}
	if err := q.InsertDecision(ctx, frauddb.InsertDecisionParams{TenantID: tenantID, FlagID: row.ID, Decision: "raised", Hold: hold,
		Rule: f.Rule, ReasonCode: f.ReasonCode, RuleVersion: int32(f.RuleVersion), SettingsVersion: settingsVersion, Inputs: detail,
		ActorType: "system", Now: now}); err != nil {
		return nil, fmt.Errorf("fraud: record decision: %w", err)
	}
	ref, err := events.SaveV(ctx, tx, tenantID, EventRaised, EventVersion, RaisedPayload{FlagUUID: row.Uuid, Rule: f.Rule, ReasonCode: f.ReasonCode,
		RuleVersion: f.RuleVersion, Severity: f.Severity, CustomerUUID: sub.customerUUID, SubjectUUID: sub.requestUUID,
		Hold: hold == HoldHeld, RaisedAt: now})
	if err != nil {
		return nil, err
	}
	return &ref, nil
}

// AssessRequest judges a redemption request that was just saved, inside the same transaction. It raises flags and
// holds and returns the events to publish after the commit. It runs in a savepoint: when a check fails, the savepoint
// is rolled back, the failure is logged and the request goes on, so a broken check can never stop a customer asking.
func (s *Service) AssessRequest(ctx context.Context, tx pgx.Tx, customerID int64, requestUUID, metal string, quantityMg int64, now time.Time) ([]events.Ref, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	sp, err := tx.Begin(ctx)
	if err != nil {
		s.log().ErrorContext(ctx, "fraud check skipped: savepoint failed", "request", requestUUID, "error", err)
		return nil, nil
	}
	refs, err := s.assess(ctx, sp, tenantID, customerID, requestUUID, metal, quantityMg, now.UTC())
	if err != nil {
		_ = sp.Rollback(context.WithoutCancel(ctx))
		s.log().ErrorContext(ctx, "fraud check failed and was skipped, the request goes on", "request", requestUUID, "error", err)
		return nil, nil
	}
	if err := sp.Commit(ctx); err != nil {
		s.log().ErrorContext(ctx, "fraud check skipped: savepoint release failed", "request", requestUUID, "error", err)
		return nil, nil
	}
	return refs, nil
}

func (s *Service) assess(ctx context.Context, tx pgx.Tx, tenantID, customerID int64, requestUUID, metal string, quantityMg int64, now time.Time) ([]events.Ref, error) {
	st, version, err := current(ctx, tx, tenantID)
	if err != nil {
		return nil, err
	}
	q := frauddb.New(tx)
	customerUUID, err := q.CustomerUUID(ctx, customerID)
	if err != nil {
		return nil, err
	}
	vf, err := s.velocityFacts(ctx, q, st.Velocity, customerID, customerUUID, now)
	if err != nil {
		return nil, err
	}
	vf.RequestUUID = requestUUID
	findings := EvalVelocity(st.Velocity, vf)
	if st.Withdrawal.Enabled {
		bought, err := q.BoughtMetalSince(ctx, frauddb.BoughtMetalSinceParams{CustomerID: customerID, Metal: frauddb.MetalT(metal),
			Since: now.Add(-time.Duration(st.Withdrawal.RecentBuyHours) * time.Hour), Until: now})
		if err != nil {
			return nil, err
		}
		findings = append(findings, EvalUnusualWithdrawal(st.Withdrawal, WithdrawalFacts{CustomerUUID: customerUUID, RequestUUID: requestUUID,
			Metal: metal, QuantityMg: quantityMg, BoughtMg: bought})...)
	}
	var refs []events.Ref
	for _, f := range findings {
		ref, err := s.raise(ctx, tx, tenantID, now, version, subject{customerID: &customerID, customerUUID: customerUUID, requestUUID: requestUUID}, f)
		if err != nil {
			return nil, err
		}
		if ref != nil {
			refs = append(refs, *ref)
		}
	}
	return refs, nil
}

func (s *Service) velocityFacts(ctx context.Context, q *frauddb.Queries, v VelocitySettings, customerID int64, customerUUID string, now time.Time) (VelocityFacts, error) {
	day := ISTDayStart(now)
	n, err := q.CountTransactionsSince(ctx, frauddb.CountTransactionsSinceParams{CustomerID: customerID,
		Since: now.Add(-time.Duration(v.WindowMinutes) * time.Minute), Until: now})
	if err != nil {
		return VelocityFacts{}, err
	}
	bought, err := q.BoughtValueSince(ctx, frauddb.BoughtValueSinceParams{CustomerID: customerID, Since: day, Until: now})
	if err != nil {
		return VelocityFacts{}, err
	}
	reqs, err := q.CountWithdrawalRequestsSince(ctx, frauddb.CountWithdrawalRequestsSinceParams{CustomerID: customerID, Since: day, Until: now})
	if err != nil {
		return VelocityFacts{}, err
	}
	return VelocityFacts{CustomerUUID: customerUUID, Now: now, TxnInWindow: n, BoughtToday: bought, WithdrawalRequestsToday: reqs}, nil
}

// OnHold reports whether a flag holds or blocks the redemption request. Staff cannot accept or complete it then.
func (s *Service) OnHold(ctx context.Context, tx pgx.Tx, requestUUID string) (bool, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return false, db.ErrNoTenant
	}
	held, err := frauddb.New(tx).IsHeld(ctx, frauddb.IsHeldParams{TenantID: tenantID, SubjectUuid: requestUUID})
	if err != nil {
		return false, fmt.Errorf("fraud: hold check: %w", err)
	}
	return held, nil
}

// Undecided reports whether the request still waits for a decision: a flag holds it and none was confirmed.
func (s *Service) Undecided(ctx context.Context, tx pgx.Tx, requestUUID string) (bool, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return false, db.ErrNoTenant
	}
	ids, err := frauddb.New(tx).UndecidedSubjects(ctx, frauddb.UndecidedSubjectsParams{TenantID: tenantID, SubjectUuid: requestUUID})
	if err != nil {
		return false, fmt.Errorf("fraud: undecided check: %w", err)
	}
	return len(ids) > 0, nil
}

// closeUnreviewed closes the tenant's held requests that nobody decided in time (withdrawal.ReviewLimit). The flag
// stays open for the review; only the request is closed.
func (s *Service) closeUnreviewed(ctx context.Context, tenantID int64) error {
	if s.Requests == nil {
		return nil
	}
	var refs []events.Ref
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		refs = nil
		ids, err := frauddb.New(tx).UndecidedSubjects(ctx, frauddb.UndecidedSubjectsParams{TenantID: tenantID})
		if err != nil || len(ids) == 0 {
			return err
		}
		refs, err = s.Requests.CloseUnreviewed(ctx, tx, ids)
		return err
	})
	if err != nil {
		return err
	}
	s.Publish(ctx, refs...)
	return nil
}

// HeldAmong tells which of the redemption requests a flag holds or blocks, in one read.
func (s *Service) HeldAmong(ctx context.Context, tx pgx.Tx, requestUUIDs []string) (map[string]bool, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	held, err := frauddb.New(tx).HeldSubjects(ctx, frauddb.HeldSubjectsParams{TenantID: tenantID, SubjectUuids: requestUUIDs})
	if err != nil {
		return nil, fmt.Errorf("fraud: held requests: %w", err)
	}
	out := make(map[string]bool, len(held))
	for _, u := range held {
		out[u] = true
	}
	return out, nil
}

// ScanResult counts what one scan did.
type ScanResult struct {
	Tenants int
	Flags   int
}

// Scan runs the checks that need no request, once, for every active tenant: velocity of customers that moved money
// today and duplicate accounts among customers that joined or were verified inside the lookback. It also closes held
// requests that nobody decided in time. A tenant that fails is
// logged and skipped. Running it again over the same facts raises nothing new.
func (s *Service) Scan(ctx context.Context) (ScanResult, error) {
	ctx = db.WithActor(ctx, db.Actor{Kind: db.ActorSystem, Ref: "fraud.scan"})
	var ids []int64
	err := s.Pool.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := frauddb.New(tx)
		if err := q.SetFraudScan(ctx); err != nil {
			return err
		}
		var err error
		ids, err = q.ActiveTenantIDs(ctx)
		return err
	})
	if err != nil {
		return ScanResult{}, fmt.Errorf("fraud: list tenants: %w", err)
	}
	var res ScanResult
	for _, id := range ids {
		if err := s.closeUnreviewed(db.WithTenantID(ctx, id), id); err != nil {
			s.log().ErrorContext(ctx, "closing unreviewed held requests failed for a tenant", "tenant", id, "error", err)
		}
		n, err := s.scanTenant(db.WithTenantID(ctx, id), id)
		if err != nil {
			s.log().ErrorContext(ctx, "fraud scan failed for a tenant, skipped", "tenant", id, "error", err)
			continue
		}
		res.Tenants++
		res.Flags += n
	}
	return res, nil
}

const defaultScanBatch = 1000

func (s *Service) scanTenant(ctx context.Context, tenantID int64) (int, error) {
	now := s.now()
	var refs []events.Ref
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		refs = refs[:0]
		st, version, err := current(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		q := frauddb.New(tx)
		if st.Velocity.Enabled {
			// Keyset paging by customer id: every active customer is looked at, however many there are.
			var afterID int64
			for {
				cust, err := q.ActiveCustomersSince(ctx, frauddb.ActiveCustomersSinceParams{Since: ISTDayStart(now), AfterID: afterID, MaxRows: s.scanBatch()})
				if err != nil {
					return err
				}
				for _, c := range cust {
					id := c.ID
					afterID = id
					vf, err := s.velocityFacts(ctx, q, st.Velocity, id, c.Uuid, now)
					if err != nil {
						return err
					}
					for _, f := range EvalVelocity(st.Velocity, vf) {
						ref, err := s.raise(ctx, tx, tenantID, now, version, subject{customerID: &id, customerUUID: c.Uuid}, f)
						if err != nil {
							return err
						}
						if ref != nil {
							refs = append(refs, *ref)
						}
					}
				}
				if len(cust) < int(s.scanBatch()) {
					break
				}
			}
		}
		if st.Duplicates.Enabled {
			// Pairs are read a page at a time (keyset on the two ids) and judged together, so a customer whose pairs
			// span two pages still gets the same findings as when they fit in one.
			since := now.Add(-time.Duration(st.Duplicates.LookbackHours) * time.Hour)
			ids := map[string]int64{}
			var pairs []DuplicatePair
			var afterNewer, afterOther int64
			for {
				rows, err := q.DuplicatePairs(ctx, frauddb.DuplicatePairsParams{TenantID: tenantID, Since: since,
					AfterNewer: afterNewer, AfterOther: afterOther, MaxRows: s.scanBatch()})
				if err != nil {
					return err
				}
				for _, r := range rows {
					afterNewer, afterOther = r.NewerID, r.OtherID
					ids[r.NewerUuid] = r.NewerID
					pairs = append(pairs, DuplicatePair{NewerUUID: r.NewerUuid, OtherUUID: r.OtherUuid, SameKYC: r.SameKyc, SameContact: r.SameContact, SameEmail: r.SameEmail})
				}
				if len(rows) < int(s.scanBatch()) {
					break
				}
			}
			for _, f := range EvalDuplicates(st.Duplicates, pairs) {
				cu, _ := f.Inputs["customer_uuid"].(string)
				id := ids[cu]
				ref, err := s.raise(ctx, tx, tenantID, now, version, subject{customerID: &id, customerUUID: cu}, f)
				if err != nil {
					return err
				}
				if ref != nil {
					refs = append(refs, *ref)
				}
			}
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	s.Publish(ctx, refs...)
	return len(refs), nil
}

// Run scans every interval until ctx ends. Errors are logged; the next tick tries again.
func (s *Service) Run(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = 5 * time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if res, err := s.Scan(ctx); err != nil {
			s.log().ErrorContext(ctx, "fraud scan failed", "error", err)
		} else if res.Flags > 0 {
			s.log().InfoContext(ctx, "fraud scan", "tenants", res.Tenants, "flags", res.Flags)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Flag is a flag as the review shows it.
type Flag struct {
	UUID            string
	Rule            string
	Severity        string
	ReasonCode      string
	RuleVersion     int32
	SettingsVersion int32
	Status          string
	Hold            string
	Inputs          map[string]any
	SubjectUUID     string
	CustomerUUID    string
	CreatedAt       time.Time
	ResolvedAt      *time.Time
	ResolutionNote  string
	// Decisions is the record of what happened to the flag, oldest first. Set by Get only.
	Decisions []Decision
}

// Decision is one row of the decision record.
type Decision struct {
	UUID            string
	Decision        string
	Hold            string
	Rule            string
	ReasonCode      string
	RuleVersion     int32
	SettingsVersion int32
	Inputs          map[string]any
	ActorType       string
	Note            string
	CreatedAt       time.Time
}

func toMap(raw []byte) map[string]any {
	m := map[string]any{}
	_ = json.Unmarshal(raw, &m)
	return m
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// ListFilter selects flags. Empty fields match everything.
type ListFilter struct {
	Status       string
	Rule         string
	CustomerUUID string
	// After is the cursor: the value NextCursor returned for the previous page ("" for the first).
	After string
	Limit int
}

// Page is a page of flags. NextCursor is empty on the last page. It is opaque: it names the last flag of the page by
// creation time and public uuid, never by an internal id.
type Page struct {
	Flags      []Flag
	NextCursor string
}

func encodeCursor(created time.Time, flagUUID string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(created.UTC().UnixMicro(), 10) + "|" + flagUUID))
}

func decodeCursor(c string) (time.Time, string, error) {
	raw, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return time.Time{}, "", ErrBadInput
	}
	ts, id, ok := strings.Cut(string(raw), "|")
	n, perr := strconv.ParseInt(ts, 10, 64)
	if !ok || perr != nil || !validUUID(id) {
		return time.Time{}, "", ErrBadInput
	}
	return time.UnixMicro(n).UTC(), id, nil
}

// List returns the tenant's flags, newest first.
func (s *Service) List(ctx context.Context, f ListFilter) (Page, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Page{}, db.ErrNoTenant
	}
	switch f.Status {
	case "", StatusOpen, StatusDismissed, StatusConfirmed:
	default:
		return Page{}, fmt.Errorf("%w: status", ErrBadInput)
	}
	switch f.Rule {
	case "", RuleVelocity, RuleDuplicateAccount, RuleUnusualWithdrawal:
	default:
		return Page{}, fmt.Errorf("%w: rule", ErrBadInput)
	}
	if f.CustomerUUID != "" && !validUUID(f.CustomerUUID) {
		return Page{}, fmt.Errorf("%w: customer", ErrBadInput)
	}
	var afterCreated time.Time
	var afterUUID string
	if f.After != "" {
		var err error
		if afterCreated, afterUUID, err = decodeCursor(f.After); err != nil {
			return Page{}, fmt.Errorf("%w: cursor", ErrBadInput)
		}
	}
	if f.Limit <= 0 || f.Limit > 100 {
		f.Limit = 50
	}
	var page Page
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := frauddb.New(tx).ListFlags(ctx, frauddb.ListFlagsParams{TenantID: tenantID, Status: f.Status, Rule: f.Rule,
			CustomerUuid: f.CustomerUUID, AfterCreated: afterCreated, AfterUuid: afterUUID, MaxRows: int32(f.Limit) + 1})
		if err != nil {
			return err
		}
		for i, r := range rows {
			if i == f.Limit {
				last := page.Flags[len(page.Flags)-1]
				page.NextCursor = encodeCursor(last.CreatedAt, last.UUID)
				break
			}
			page.Flags = append(page.Flags, Flag{UUID: r.Uuid, Rule: r.Rule, Severity: r.Severity, ReasonCode: r.ReasonCode, RuleVersion: r.RuleVersion,
				SettingsVersion: r.SettingsVersion, Status: r.Status, Hold: r.Hold, Inputs: toMap(r.Detail), SubjectUUID: r.SubjectUuid,
				CustomerUUID: r.CustomerUuid, CreatedAt: r.CreatedAt, ResolvedAt: r.ResolvedAt, ResolutionNote: deref(r.ResolutionNote)})
		}
		return nil
	})
	if err != nil {
		return Page{}, fmt.Errorf("fraud: list: %w", err)
	}
	return page, nil
}

// Get returns one flag with its decision record. A flag of another tenant is not found.
func (s *Service) Get(ctx context.Context, flagUUID string) (Flag, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Flag{}, db.ErrNoTenant
	}
	if !validUUID(flagUUID) {
		return Flag{}, ErrNotFound
	}
	var out Flag
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := frauddb.New(tx)
		r, err := q.GetFlag(ctx, frauddb.GetFlagParams{TenantID: tenantID, Uuid: flagUUID})
		if err != nil {
			return err
		}
		out = Flag{UUID: r.Uuid, Rule: r.Rule, Severity: r.Severity, ReasonCode: r.ReasonCode, RuleVersion: r.RuleVersion,
			SettingsVersion: r.SettingsVersion, Status: r.Status, Hold: r.Hold, Inputs: toMap(r.Detail), SubjectUUID: r.SubjectUuid,
			CustomerUUID: r.CustomerUuid, CreatedAt: r.CreatedAt, ResolvedAt: r.ResolvedAt, ResolutionNote: deref(r.ResolutionNote)}
		ds, err := q.ListDecisions(ctx, frauddb.ListDecisionsParams{TenantID: tenantID, FlagID: r.ID})
		if err != nil {
			return err
		}
		for _, d := range ds {
			out.Decisions = append(out.Decisions, Decision{UUID: d.Uuid, Decision: d.Decision, Hold: d.Hold, Rule: d.Rule, ReasonCode: d.ReasonCode,
				RuleVersion: d.RuleVersion, SettingsVersion: d.SettingsVersion, Inputs: toMap(d.Inputs), ActorType: d.ActorType, Note: d.Note, CreatedAt: d.CreatedAt})
		}
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Flag{}, ErrNotFound
	}
	if err != nil {
		return Flag{}, fmt.Errorf("fraud: get: %w", err)
	}
	return out, nil
}

// Actor is who resolves a flag, for the decision record and the audit row.
type Actor struct {
	StaffID int64
	IP      string
}

// Resolve closes an open flag with a note. "dismissed" says it was a false alarm and releases a hold, so staff can go
// on with the request; when it was the last hold, the request gets a new code and a fresh time limit. "confirmed" says
// it is real: a hold becomes a block and the request cannot be accepted or completed, only rejected. Neither touches
// the ledger. A resolved flag cannot be resolved again.
func (s *Service) Resolve(ctx context.Context, a Actor, flagUUID, resolution, note string) (Flag, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Flag{}, db.ErrNoTenant
	}
	if !validUUID(flagUUID) {
		return Flag{}, ErrNotFound
	}
	note = strings.TrimSpace(note)
	switch {
	case resolution != StatusDismissed && resolution != StatusConfirmed:
		return Flag{}, fmt.Errorf("%w: resolution must be dismissed or confirmed", ErrBadInput)
	case note == "":
		return Flag{}, fmt.Errorf("%w: a note is required", ErrBadInput)
	case utf8.RuneCountInString(note) > 1000:
		return Flag{}, fmt.Errorf("%w: note is longer than 1000 characters", ErrBadInput)
	case a.StaffID <= 0:
		return Flag{}, fmt.Errorf("%w: a staff member is required", ErrBadInput)
	}
	release := func(context.Context, pgx.Tx) error { return nil }
	committed := false
	if resolution == StatusDismissed && s.Requests != nil {
		// What a flag holds never changes while it is open, so reading it before the transaction is safe.
		flag, err := s.Get(ctx, flagUUID)
		if err != nil {
			return Flag{}, err
		}
		if flag.Status == StatusOpen && flag.Hold == HoldHeld && flag.SubjectUUID != "" {
			apply, finish, err := s.Requests.PrepareRelease(ctx, flag.SubjectUUID)
			if err != nil {
				return Flag{}, fmt.Errorf("fraud: resolve: %w", err)
			}
			release = apply
			defer func() { finish(ctx, committed) }()
		}
	}
	now := s.now()
	var (
		ref     events.Ref
		notices []events.Ref
		already bool
	)
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		notices, already = nil, false // a retried transaction starts again
		q := frauddb.New(tx)
		f, err := q.LockFlag(ctx, frauddb.LockFlagParams{TenantID: tenantID, Uuid: flagUUID})
		if err != nil {
			return err
		}
		if f.Status != StatusOpen {
			already = true
			return nil
		}
		hold := f.Hold
		switch {
		case resolution == StatusDismissed && (hold == HoldHeld || hold == HoldBlocked):
			hold = HoldReleased
		case resolution == StatusConfirmed && hold == HoldHeld:
			hold = HoldBlocked
		}
		if err := q.ResolveFlag(ctx, frauddb.ResolveFlagParams{TenantID: tenantID, ID: f.ID, Status: resolution, Hold: hold,
			StaffID: &a.StaffID, Now: &now, Note: &note}); err != nil {
			return err
		}
		if err := q.InsertDecision(ctx, frauddb.InsertDecisionParams{TenantID: tenantID, FlagID: f.ID, Decision: resolution, Hold: hold,
			Rule: f.Rule, ReasonCode: f.ReasonCode, RuleVersion: f.RuleVersion, SettingsVersion: f.SettingsVersion, Inputs: f.Detail,
			ActorType: "staff", ActorID: &a.StaffID, Note: note, Now: now}); err != nil {
			return err
		}
		if err := audit.Append(ctx, tx, tenantID, now, audit.Entry{ActorType: "staff", ActorID: a.StaffID, IP: a.IP,
			Action: "fraud_flag." + resolution, Entity: "fraud_flag", EntityID: f.ID,
			Detail: map[string]any{"flag": flagUUID, "rule": f.Rule, "reason_code": f.ReasonCode, "hold": hold}}); err != nil {
			return err
		}
		switch {
		case hold == HoldReleased:
			if err := release(ctx, tx); err != nil {
				return err
			}
		case hold == HoldBlocked && s.Requests != nil:
			if notices, err = s.Requests.Block(ctx, tx, f.SubjectUuid); err != nil {
				return err
			}
		}
		ref, err = events.SaveV(ctx, tx, tenantID, EventResolved, EventVersion, ResolvedPayload{FlagUUID: flagUUID, Rule: f.Rule,
			ReasonCode: f.ReasonCode, Resolution: resolution, Hold: hold, SubjectUUID: f.SubjectUuid, ResolvedAt: now})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Flag{}, ErrNotFound
	}
	if err != nil {
		return Flag{}, fmt.Errorf("fraud: resolve: %w", err)
	}
	if already {
		return Flag{}, ErrAlreadyResolved
	}
	committed = true
	s.Publish(ctx, append(notices, ref)...)
	return s.Get(ctx, flagUUID)
}

// SettingsVersion is one saved version of the limits.
type SettingsVersion struct {
	Version   int32
	Settings  Settings
	Note      string
	CreatedAt time.Time
	// Default is true for the built in limits of a tenant that saved none (version 0).
	Default bool
}

// GetSettings returns the limits in force.
func (s *Service) GetSettings(ctx context.Context) (SettingsVersion, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return SettingsVersion{}, db.ErrNoTenant
	}
	var out SettingsVersion
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		st, v, err := current(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		out = SettingsVersion{Version: v, Settings: st, Default: v == 0}
		if v > 0 {
			r, err := frauddb.New(tx).LatestSettings(ctx, tenantID)
			if err != nil {
				return err
			}
			out.Note, out.CreatedAt = r.Note, r.CreatedAt
		}
		return nil
	})
	if err != nil {
		return SettingsVersion{}, fmt.Errorf("fraud: settings: %w", err)
	}
	return out, nil
}

// SettingsHistory returns the saved versions, newest first.
func (s *Service) SettingsHistory(ctx context.Context, limit int) ([]SettingsVersion, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	var out []SettingsVersion
	err := s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := frauddb.New(tx).ListSettings(ctx, frauddb.ListSettingsParams{TenantID: tenantID, MaxRows: int32(limit)})
		if err != nil {
			return err
		}
		for _, r := range rows {
			st := Defaults()
			if err := json.Unmarshal(r.Settings, &st); err != nil {
				return err
			}
			out = append(out, SettingsVersion{Version: r.Version, Settings: st, Note: r.Note, CreatedAt: r.CreatedAt})
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("fraud: settings history: %w", err)
	}
	return out, nil
}

// SaveSettings validates the limits and saves them as the next version. Old versions are kept and flags keep the
// version that raised them.
func (s *Service) SaveSettings(ctx context.Context, a Actor, st Settings, note string) (SettingsVersion, error) {
	// The limits stay after an impersonation ends, so only the shop itself sets them.
	if err := auth.CheckNotImpersonating(ctx); err != nil {
		return SettingsVersion{}, err
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return SettingsVersion{}, db.ErrNoTenant
	}
	if err := st.Validate(); err != nil {
		return SettingsVersion{}, err
	}
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > 500 {
		return SettingsVersion{}, fmt.Errorf("%w: note is longer than 500 characters", ErrBadInput)
	}
	raw, err := json.Marshal(st)
	if err != nil {
		return SettingsVersion{}, err
	}
	now := s.now()
	var out SettingsVersion
	err = s.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := frauddb.New(tx)
		if err := q.LockSettings(ctx, tenantID); err != nil {
			return err
		}
		_, v, err := current(ctx, tx, tenantID)
		if err != nil {
			return err
		}
		var by *int64
		if a.StaffID > 0 {
			by = &a.StaffID
		}
		row, err := q.InsertSettings(ctx, frauddb.InsertSettingsParams{TenantID: tenantID, Version: v + 1, Settings: raw, Note: note, CreatedBy: by, Now: now})
		if err != nil {
			return err
		}
		out = SettingsVersion{Version: row.Version, Settings: st, Note: note, CreatedAt: row.CreatedAt}
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{ActorType: "staff", ActorID: a.StaffID, IP: a.IP,
			Action: "fraud_settings.save", Entity: "fraud_settings", EntityID: row.ID, Detail: map[string]any{"version": row.Version}})
	})
	if err != nil {
		return SettingsVersion{}, fmt.Errorf("fraud: save settings: %w", err)
	}
	return out, nil
}
