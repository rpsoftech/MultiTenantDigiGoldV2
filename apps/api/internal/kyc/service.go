package kyc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/kyc/kycdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notifydelivery"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Verification states, matching kyc_verifications.status.
const (
	StatusPending  = "pending"
	StatusVerified = "verified"
	StatusRejected = "rejected"
	StatusFailed   = "failed"
)

// Customer KYC tiers, matching kyc_tier_t.
const (
	TierNone = "none"
	TierFull = "full"
)

// Errors returned by the service.
var (
	ErrNotFound        = errors.New("kyc: not found")
	ErrBadRequest      = errors.New("kyc: invalid request")
	ErrKeyConflict     = errors.New("kyc: idempotency key was used for a different request")
	ErrAlreadyVerified = errors.New("kyc: customer is already verified")
	ErrInProgress      = errors.New("kyc: a verification is already in progress")
	ErrNoTerms         = errors.New("kyc: no terms have been published")
	// ErrProfileIncomplete: there is no name to compare with the PAN holder's.
	ErrProfileIncomplete = errors.New("kyc: the customer has not given a name")
	ErrTooManyAttempts   = errors.New("kyc: too many refused attempts")
)

// A customer gets this many refused answers (a name that does not match, a PAN the provider refuses) inside
// refusedWindow, so nobody can try name after name against a PAN that is not theirs.
const (
	MaxRefusedAttempts = 5
	refusedWindow      = 24 * time.Hour
)

const (
	pendingIndex    = "kyc_verifications_one_pending"
	maxTermsVersion = 50
)

// codeNameMismatch: the PAN is real and is not in the customer's name.
const codeNameMismatch = "name_mismatch"

// Notices queues customer messages in the caller's transaction and publishes them after the commit.
// *notifydelivery.Notifier implements it.
type Notices interface {
	Enqueue(ctx context.Context, tx pgx.Tx, tenantID int64, r notifydelivery.Request) (events.Ref, error)
	Publish(ctx context.Context, refs ...events.Ref)
}

// Service verifies customers. Every method needs the tenant in its context (db.WithTenantID).
type Service struct {
	DB *db.Pool
	// Verifiers holds the providers. Provider names the one used for new attempts.
	Verifiers *Registry
	Provider  string
	Notices   Notices
	Log       *slog.Logger

	// Now is the clock. Nil means time.Now.
	Now func() time.Time
	// VerifyTimeout bounds the provider call. Zero means 20 seconds.
	VerifyTimeout time.Duration
	// StaleAfter is how long an attempt may stay pending before the next attempt expires it. Zero means 2 minutes.
	StaleAfter time.Duration
}

// New checks the collaborators and returns a service.
func New(pool *db.Pool, verifiers *Registry, provider string, notices Notices, log *slog.Logger) (*Service, error) {
	if pool == nil || verifiers == nil || notices == nil || log == nil {
		return nil, errors.New("kyc: pool, verifiers, notices and logger are required")
	}
	if _, err := verifiers.Get(provider); err != nil {
		return nil, err
	}
	return &Service{DB: pool, Verifiers: verifiers, Provider: provider, Notices: notices, Log: log}, nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) verifyTimeout() time.Duration {
	if s.VerifyTimeout > 0 {
		return s.VerifyTimeout
	}
	return 20 * time.Second
}

func (s *Service) staleAfter() time.Duration {
	if s.StaleAfter > 0 {
		return s.StaleAfter
	}
	return 2 * time.Minute
}

// Verification is one attempt as the API shows it. It holds masked values only.
type Verification struct {
	UUID         string
	CustomerUUID string
	TermsVersion string
	Provider     string
	ProviderRef  string
	Status       string
	PANMasked    string
	AadhaarLast4 string
	FailureCode  string
	CreatedAt    time.Time
	CompletedAt  *time.Time
	// Replayed is true when an earlier call with the same idempotency key already started it.
	Replayed bool

	id int64
}

// Terms is a published terms version.
type Terms struct {
	Version string
	BodyURL string
}

// Status is a customer's KYC state.
type Status struct {
	Tier         string
	Provider     string
	PANMasked    string
	AadhaarLast4 string
	VerifiedAt   *time.Time
	// Latest is the most recent attempt, nil when there is none.
	Latest *Verification
}

// StartInput is what a customer supplies. PAN is used for the provider call and then dropped.
type StartInput struct {
	PAN          string
	TermsVersion string
	// Consent must be true: the customer accepted the terms version.
	Consent bool
	Key     string
}

func (in StartInput) validate() error {
	switch {
	case in.Key == "" || len(in.Key) > txhttp.MaxKeyLen:
		return fmt.Errorf("%w: idempotency key", ErrBadRequest)
	case !ValidPAN(in.PAN):
		return fmt.Errorf("%w: pan", ErrBadRequest)
	case in.TermsVersion == "" || len(in.TermsVersion) > maxTermsVersion:
		return fmt.Errorf("%w: terms_version", ErrBadRequest)
	case !in.Consent:
		return fmt.Errorf("%w: consent is required", ErrBadRequest)
	}
	return nil
}

func fromGet(r kycdb.GetVerificationRow) Verification {
	return toVerification(r.ID, r.Uuid, r.CustomerUuid, r.TermsVersion, r.Provider, r.ProviderRef, r.Status, r.PanMasked,
		r.AadhaarLast4, r.FailureCode, r.CreatedAt, r.CompletedAt)
}

func fromKey(r kycdb.GetVerificationByKeyRow) Verification {
	return toVerification(r.ID, r.Uuid, r.CustomerUuid, r.TermsVersion, r.Provider, r.ProviderRef, r.Status, r.PanMasked,
		r.AadhaarLast4, r.FailureCode, r.CreatedAt, r.CompletedAt)
}

func fromLatest(r kycdb.GetLatestVerificationRow) Verification {
	return toVerification(r.ID, r.Uuid, r.CustomerUuid, r.TermsVersion, r.Provider, r.ProviderRef, r.Status, r.PanMasked,
		r.AadhaarLast4, r.FailureCode, r.CreatedAt, r.CompletedAt)
}

func toVerification(id int64, uuid, customer, terms, provider string, ref *string, status, pan string, aadhaar, code *string,
	created time.Time, completed *time.Time) Verification {
	return Verification{
		id: id, UUID: uuid, CustomerUUID: customer, TermsVersion: terms, Provider: provider, ProviderRef: deref(ref), Status: status,
		PANMasked: pan, AadhaarLast4: deref(aadhaar), FailureCode: deref(code), CreatedAt: created, CompletedAt: completed,
	}
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func customerOnly(ctx context.Context, p auth.Principal) (int64, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return 0, db.ErrNoTenant
	}
	if p.Type != auth.SubjectCustomer || p.CustomerID <= 0 {
		return 0, auth.ErrForbidden
	}
	return tenantID, nil
}

// CurrentTerms returns the newest published terms, which the customer accepts when starting a verification.
func (s *Service) CurrentTerms(ctx context.Context, p auth.Principal) (Terms, error) {
	if _, err := customerOnly(ctx, p); err != nil {
		return Terms{}, err
	}
	var out Terms
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		t, err := kycdb.New(tx).GetCurrentTerms(ctx)
		out = Terms{Version: t.Version, BodyURL: t.BodyUrl}
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Terms{}, ErrNoTerms
	}
	return out, err
}

// Status returns the signed in customer's KYC state and latest attempt.
func (s *Service) Status(ctx context.Context, p auth.Principal) (Status, error) {
	if _, err := customerOnly(ctx, p); err != nil {
		return Status{}, err
	}
	var out Status
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := kycdb.New(tx)
		c, err := q.GetCustomerKYC(ctx, p.CustomerID)
		if err != nil {
			return err
		}
		out = Status{Tier: c.KycTier, Provider: deref(c.KycProvider), PANMasked: deref(c.KycPanMasked),
			AadhaarLast4: deref(c.KycAadhaarLast4), VerifiedAt: c.KycVerifiedAt}
		v, err := q.GetLatestVerification(ctx, p.CustomerID)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		lv := fromLatest(v)
		out.Latest = &lv
		return nil
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Status{}, ErrNotFound
	}
	return out, err
}

// Get returns one attempt of the signed in customer.
func (s *Service) Get(ctx context.Context, p auth.Principal, verificationUUID string) (Verification, error) {
	if _, err := customerOnly(ctx, p); err != nil {
		return Verification{}, err
	}
	if !txhttp.ValidUUID(verificationUUID) {
		return Verification{}, ErrNotFound
	}
	var out Verification
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		row, err := kycdb.New(tx).GetVerification(ctx, verificationUUID)
		out = fromGet(row)
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && out.CustomerUUID != p.SubjectUUID) {
		return Verification{}, ErrNotFound
	}
	return out, err
}

// Start records the customer's consent and a pending attempt, asks the provider outside any transaction, then
// records the verdict and queues the customer's notification. A customer needs a name on their profile first, because
// the PAN holder's name is compared with it, and gets MaxRefusedAttempts refusals a day. Calling it again with the
// same idempotency key, PAN, terms version and customer returns the first attempt and asks the provider nothing.
func (s *Service) Start(ctx context.Context, p auth.Principal, in StartInput, ip string) (Verification, error) {
	if err := in.validate(); err != nil {
		return Verification{}, err
	}
	tenantID, err := customerOnly(ctx, p)
	if err != nil {
		return Verification{}, err
	}
	verifier, err := s.Verifiers.Get(s.Provider)
	if err != nil {
		return Verification{}, err
	}
	now := s.now()
	masked := MaskPAN(in.PAN)
	ip = cleanIP(ip)

	var (
		cur      Verification
		replayed bool
		name     string
	)
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := kycdb.New(tx)
		// Locked first, so a second call of this customer waits and then sees what the first one left.
		c, err := q.LockCustomerKYC(ctx, p.CustomerID)
		if err != nil {
			return fmt.Errorf("kyc: load customer: %w", err)
		}
		// A repeat of an earlier call is answered from the first one, before any other rule is looked at.
		prev, err := q.GetVerificationByKey(ctx, kycdb.GetVerificationByKeyParams{TenantID: tenantID, IdempotencyKey: in.Key})
		if err == nil {
			cur, replayed = fromKey(prev), true
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("kyc: load by key: %w", err)
		}
		// Only the current version can be accepted: a newer publish retires the older ones for new attempts.
		terms, err := q.GetCurrentTerms(ctx)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && terms.Version != in.TermsVersion) {
			return fmt.Errorf("%w: terms_version", ErrBadRequest)
		}
		if err != nil {
			return fmt.Errorf("kyc: load terms: %w", err)
		}
		if c.KycTier == TierFull {
			return ErrAlreadyVerified
		}
		if len(nameWords(c.Name)) == 0 {
			return ErrProfileIncomplete
		}
		name = c.Name
		refused, err := q.CountRefusedAttempts(ctx, kycdb.CountRefusedAttemptsParams{
			CustomerID: p.CustomerID, Since: now.Add(-refusedWindow)})
		if err != nil {
			return fmt.Errorf("kyc: count refused: %w", err)
		}
		if refused >= MaxRefusedAttempts {
			return ErrTooManyAttempts
		}
		consentID, err := q.InsertConsent(ctx, kycdb.InsertConsentParams{
			TenantID: tenantID, CustomerID: p.CustomerID, TermsVersionID: terms.ID, Now: now, Ip: ip})
		if errors.Is(err, pgx.ErrNoRows) { // accepted before: the first acceptance stays the evidence
			consentID, err = q.GetConsent(ctx, kycdb.GetConsentParams{CustomerID: p.CustomerID, TermsVersionID: terms.ID})
		}
		if err != nil {
			return fmt.Errorf("kyc: consent: %w", err)
		}
		expired, err := q.ExpireStalePending(ctx, kycdb.ExpireStalePendingParams{
			CustomerID: p.CustomerID, Now: &now, OlderThan: now.Add(-s.staleAfter())})
		if err != nil {
			return fmt.Errorf("kyc: expire stale: %w", err)
		}
		for _, id := range expired {
			if err := audit.Append(ctx, tx, tenantID, now, audit.Entry{
				ActorType: "customer", ActorID: p.CustomerID, Action: "kyc_failed", Entity: "kyc_verification", EntityID: id, IP: ip,
				Detail: map[string]any{"failure_code": "timeout"},
			}); err != nil {
				return err
			}
		}
		row, err := q.InsertVerification(ctx, kycdb.InsertVerificationParams{
			TenantID: tenantID, CustomerID: p.CustomerID, ConsentID: consentID, Provider: verifier.Name(),
			PanMasked: masked, IdempotencyKey: in.Key, Now: now})
		if errors.Is(err, pgx.ErrNoRows) { // a concurrent call with the same key committed first: answer from it
			prev, err := q.GetVerificationByKey(ctx, kycdb.GetVerificationByKeyParams{TenantID: tenantID, IdempotencyKey: in.Key})
			if err != nil {
				return fmt.Errorf("kyc: load by key: %w", err)
			}
			cur, replayed = fromKey(prev), true
			return nil
		}
		if err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && pg.ConstraintName == pendingIndex {
				return ErrInProgress
			}
			return fmt.Errorf("kyc: insert: %w", err)
		}
		got, err := q.GetVerification(ctx, row.Uuid)
		if err != nil {
			return fmt.Errorf("kyc: load: %w", err)
		}
		cur = fromGet(got)
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "customer", ActorID: p.CustomerID, Action: "kyc_requested", Entity: "kyc_verification", EntityID: cur.id, IP: ip,
			Detail: map[string]any{"provider": verifier.Name(), "terms_version": in.TermsVersion, "pan_masked": masked},
		})
	})
	if err != nil {
		return Verification{}, err
	}
	if replayed {
		if cur.CustomerUUID != p.SubjectUUID || cur.TermsVersion != in.TermsVersion || cur.PANMasked != masked {
			return Verification{}, ErrKeyConflict
		}
		cur.Replayed = true
		return cur, nil
	}

	// The provider is asked outside any transaction. The PAN is only in this stack frame and the request value.
	callCtx, cancel := context.WithTimeout(ctx, s.verifyTimeout())
	res, verr := verifier.VerifyPAN(callCtx, VerifyRequest{Key: cur.UUID, PAN: in.PAN, CustomerName: name})
	cancel()
	return s.finish(ctx, tenantID, p, cur, res, verr, ip)
}

// finish records the provider's answer. An error from the provider is no verdict on the customer: the attempt is
// closed as failed and nobody is told they were rejected. A confirmed PAN raises the tier only when its holder's name
// matches the name the profile has at that moment; the holder's name goes no further than that comparison.
func (s *Service) finish(ctx context.Context, tenantID int64, p auth.Principal, cur Verification, res Result, verr error, ip string) (Verification, error) {
	now := s.now()
	status, code, ref := StatusFailed, "provider_unavailable", ""
	var aadhaar string
	switch {
	case verr != nil:
		s.Log.WarnContext(ctx, "kyc provider call failed", "provider", cur.Provider, "verification", cur.UUID, "error", verr)
	case res.Verdict == Verified && res.ProviderRef != "" && len(nameWords(res.HolderName)) > 0:
		status, code, ref = StatusVerified, "", res.ProviderRef
		if validLast4(res.AadhaarLast4) {
			aadhaar = res.AadhaarLast4
		}
	case res.Verdict == Rejected:
		status, code, ref = StatusRejected, cleanCode(res.FailureCode), res.ProviderRef
	default:
		s.Log.WarnContext(ctx, "kyc provider answer not usable", "provider", cur.Provider, "verification", cur.UUID)
		code = "bad_provider_answer"
	}

	var refs []events.Ref
	out := cur
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		refs = nil
		q := kycdb.New(tx)
		status, code, aadhaar := status, code, aadhaar
		if status == StatusVerified {
			c, err := q.LockCustomerKYC(ctx, p.CustomerID)
			if err != nil {
				return fmt.Errorf("kyc: load customer: %w", err)
			}
			if !NameMatches(c.Name, res.HolderName) {
				status, code, aadhaar = StatusFailed, codeNameMismatch, ""
			}
		}
		_, err := q.CompleteVerification(ctx, kycdb.CompleteVerificationParams{
			ID: cur.id, Status: status, ProviderRef: nilIfEmpty(ref), AadhaarLast4: nilIfEmpty(aadhaar),
			FailureCode: nilIfEmpty(code), Now: &now})
		if errors.Is(err, pgx.ErrNoRows) { // already completed (expired by a later attempt): keep what is stored
			got, gerr := q.GetVerification(ctx, cur.UUID)
			if gerr != nil {
				return fmt.Errorf("kyc: reload: %w", gerr)
			}
			out = fromGet(got)
			return nil
		}
		if err != nil {
			return fmt.Errorf("kyc: complete: %w", err)
		}
		if status == StatusVerified {
			if _, err := q.MarkCustomerVerified(ctx, kycdb.MarkCustomerVerifiedParams{
				ID: p.CustomerID, Provider: &cur.Provider, ProviderRef: &ref, PanMasked: &cur.PANMasked,
				AadhaarLast4: nilIfEmpty(aadhaar), Now: &now}); err != nil {
				return fmt.Errorf("kyc: mark customer: %w", err)
			}
			r, err := events.Save(ctx, tx, tenantID, EventVerified, VerifiedPayload{CustomerUUID: p.SubjectUUID, Tier: TierFull, VerifiedAt: now})
			if err != nil {
				return fmt.Errorf("kyc: event: %w", err)
			}
			refs = append(refs, r)
		}
		if err := audit.Append(ctx, tx, tenantID, now, audit.Entry{
			ActorType: "customer", ActorID: p.CustomerID, Action: "kyc_" + status, Entity: "kyc_verification", EntityID: cur.id, IP: ip,
			Detail: map[string]any{"provider": cur.Provider, "provider_ref": ref, "failure_code": code},
		}); err != nil {
			return err
		}
		if req, ok := notice(status, code, p.SubjectUUID); ok {
			r, err := s.Notices.Enqueue(ctx, tx, tenantID, req)
			if err != nil {
				return fmt.Errorf("kyc: notice: %w", err)
			}
			refs = append(refs, r)
		}
		got, err := q.GetVerification(ctx, cur.UUID)
		if err != nil {
			return fmt.Errorf("kyc: reload: %w", err)
		}
		out = fromGet(got)
		return nil
	})
	if err != nil {
		return Verification{}, err
	}
	s.Notices.Publish(ctx, refs...)
	return out, nil
}

// notice is the message a customer gets for an outcome. An attempt that failed with no verdict (provider down) sends
// none: the customer sees the status in the response and can try again.
func notice(status, code, customerUUID string) (notifydelivery.Request, bool) {
	switch {
	case status == StatusVerified:
		return notifydelivery.Request{Kind: notify.KindKYCVerified, CustomerUUID: customerUUID}, true
	case status == StatusRejected, code == codeNameMismatch:
		return notifydelivery.Request{Kind: notify.KindKYCRejected, CustomerUUID: customerUUID,
			Params: map[string]string{"reason": rejectionText(code)}}, true
	}
	return notifydelivery.Request{}, false
}

func rejectionText(code string) string {
	switch code {
	case "invalid_pan":
		return "the PAN could not be verified"
	case codeNameMismatch:
		return "the name on your profile does not match the name on the PAN"
	}
	return "the verification was not successful"
}

// cleanIP returns ip as a canonical address, or 0.0.0.0 when it is empty or not an address, so a bad value from a proxy
// never fails the request. The consent row needs an address; 0.0.0.0 reads as unknown.
func cleanIP(ip string) string {
	if a, err := netip.ParseAddr(strings.TrimSpace(ip)); err == nil {
		return a.WithZone("").String()
	}
	return "0.0.0.0"
}

func validLast4(s string) bool {
	if len(s) != 4 {
		return false
	}
	for i := 0; i < 4; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func nilIfEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
