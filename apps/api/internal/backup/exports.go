package backup

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/backup/backupdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

// Export statuses and kinds.
const (
	StatusPending   = "pending"
	StatusCompleted = "completed"
	StatusFailed    = "failed"
	StatusExpired   = "expired"

	KindNightly  = "nightly"
	KindOnDemand = "on_demand"
)

// Defaults.
const (
	DefaultLinkTTL     = 15 * time.Minute
	MaxLinkTTL         = 24 * time.Hour
	DefaultOnDemandTTL = 7 * 24 * time.Hour
	DefaultNightlyTTL  = 30 * 24 * time.Hour
	// DefaultMaxPending is how many exports one tenant may have waiting for the worker at the same time.
	DefaultMaxPending = 3
	// MaxListLimit caps the export list.
	MaxListLimit = 100
	// nightlyAfterHour is the IST hour after which a day's nightly export is queued.
	nightlyAfterHour = 1
	pendingBatch     = 20
	exportJob        = "export.run"
)

var (
	// ErrNotFound is an export the tenant does not have. An export of another tenant looks the same.
	ErrNotFound = errors.New("backup: export not found")
	// ErrNotReady is an export that is not completed, or whose object is gone.
	ErrNotReady = errors.New("backup: export is not ready")
	// ErrBadLink is a download link that is malformed, forged, for another tenant or expired. The cause is not told apart.
	ErrBadLink = errors.New("backup: bad or expired link")
	// ErrTooManyPending means the tenant already has the most exports waiting that it may have.
	ErrTooManyPending = errors.New("backup: too many exports are waiting")
	// ErrNoLinkSecret means links are not configured.
	ErrNoLinkSecret = errors.New("backup: BACKUP_LINK_SECRET is not set")
)

// Export is a registered export as the tenant reads it.
type Export struct {
	ID          int64
	UUID        string
	Kind        string
	Date        string // IST day, YYYY-MM-DD
	Status      string
	SizeBytes   int64
	SHA256      string
	TableRows   map[string]int
	FailureCode string
	CreatedAt   time.Time
	CompletedAt *time.Time
	ExpiresAt   time.Time
}

func fromRow(r backupdb.TenantExport) Export {
	e := Export{ID: r.ID, UUID: r.Uuid, Kind: r.Kind, Date: r.ExportDate.Format("2006-01-02"), Status: r.Status, CreatedAt: r.CreatedAt,
		CompletedAt: r.CompletedAt, ExpiresAt: r.ExpiresAt}
	if r.SizeBytes != nil {
		e.SizeBytes = *r.SizeBytes
	}
	if r.Sha256 != nil {
		e.SHA256 = *r.Sha256
	}
	if r.FailureCode != nil {
		e.FailureCode = *r.FailureCode
	}
	if len(r.TableRows) > 0 {
		_ = json.Unmarshal(r.TableRows, &e.TableRows)
	}
	return e
}

var ist = time.FixedZone("IST", 5*3600+1800)

// istDay is the IST calendar day of t, as a UTC midnight date value.
func istDay(t time.Time) time.Time {
	y, m, d := t.In(ist).Date()
	return time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
}

func (s *Service) maxPending() int {
	if s.MaxPending > 0 {
		return s.MaxPending
	}
	return DefaultMaxPending
}

func (s *Service) onDemandTTL() time.Duration {
	if s.OnDemandTTL > 0 {
		return s.OnDemandTTL
	}
	return DefaultOnDemandTTL
}

func (s *Service) nightlyTTL() time.Duration {
	if s.NightlyTTL > 0 {
		return s.NightlyTTL
	}
	return DefaultNightlyTTL
}

// Caller is who asks, for the audit trail.
type Caller struct {
	StaffID int64
	IP      string
}

// Request registers an on demand export of the tenant in ctx and returns it; the worker builds it. The same key
// returns the export that key made before, whatever its state, and writes nothing and no audit row a second time.
func (s *Service) Request(ctx context.Context, who Caller, key string) (Export, bool, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Export{}, false, db.ErrNoTenant
	}
	now := s.now()
	var (
		out     Export
		created bool
	)
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := backupdb.New(tx)
		var by *int64
		if who.StaffID > 0 {
			by = &who.StaffID
		}
		if err := q.LockExports(ctx, tenantID); err != nil {
			return err
		}
		// The same key returns the export it made before, even when the cap is reached.
		row, err := q.ExportByKey(ctx, backupdb.ExportByKeyParams{TenantID: tenantID, IdempotencyKey: "req-" + key})
		switch {
		case err == nil:
		case errors.Is(err, pgx.ErrNoRows):
			n, err := q.CountPendingExports(ctx, tenantID)
			if err != nil {
				return err
			}
			if n >= int64(s.maxPending()) {
				return ErrTooManyPending
			}
			if row, err = q.InsertExport(ctx, backupdb.InsertExportParams{TenantID: tenantID, Kind: KindOnDemand, ExportDate: istDay(now),
				IdempotencyKey: "req-" + key, RequestedBy: by, CreatedAt: now, ExpiresAt: now.Add(s.onDemandTTL())}); err != nil {
				return err
			}
			created = true
		default:
			return err
		}
		out = fromRow(row)
		if !created {
			return nil
		}
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{ActorType: "staff", ActorID: who.StaffID, Action: "export.requested",
			Entity: "tenant_export", EntityID: row.ID, IP: who.IP, Detail: map[string]any{"export": row.Uuid}})
	})
	return out, created, err
}

// List returns the tenant's exports, newest first.
func (s *Service) List(ctx context.Context, limit int) ([]Export, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	if limit < 1 || limit > MaxListLimit {
		limit = 30
	}
	var out []Export
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := backupdb.New(tx).ListExports(ctx, backupdb.ListExportsParams{TenantID: tenantID, MaxRows: int32(limit)})
		for _, r := range rows {
			out = append(out, fromRow(r))
		}
		return err
	})
	return out, err
}

// Get returns one export of the tenant.
func (s *Service) Get(ctx context.Context, id string) (Export, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Export{}, db.ErrNoTenant
	}
	var out Export
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r, err := backupdb.New(tx).ExportByUUID(ctx, backupdb.ExportByUUIDParams{TenantID: tenantID, Uuid: id})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		out = fromRow(r)
		return err
	})
	return out, err
}

// linkPayload is what a download link signs.
type linkPayload struct {
	Tenant string `json:"t"`
	Export string `json:"e"`
	Expiry int64  `json:"x"`
}

func (s *Service) sign(payload []byte) []byte {
	m := hmac.New(sha256.New, s.LinkSecret)
	m.Write([]byte("backup-link:"))
	m.Write(payload)
	return m.Sum(nil)
}

func (s *Service) linkTTL() time.Duration {
	if s.LinkTTL > 0 && s.LinkTTL <= MaxLinkTTL {
		return s.LinkTTL
	}
	return DefaultLinkTTL
}

// Link is a signed download link token for one export.
type Link struct {
	Token     string
	ExpiresAt time.Time
}

// IssueLink makes a download link for a completed export of the tenant. The token is signed with BACKUP_LINK_SECRET,
// names the tenant and the export and stops working at ExpiresAt. Issuing is audited.
func (s *Service) IssueLink(ctx context.Context, who Caller, tenantUUID, id string) (Link, error) {
	if err := auth.CheckNotImpersonating(ctx); err != nil {
		return Link{}, err
	}
	if len(s.LinkSecret) == 0 {
		return Link{}, ErrNoLinkSecret
	}
	e, err := s.Get(ctx, id)
	if err != nil {
		return Link{}, err
	}
	now := s.now()
	if e.Status != StatusCompleted || !now.Before(e.ExpiresAt) {
		return Link{}, ErrNotReady
	}
	exp := now.Add(s.linkTTL())
	if exp.After(e.ExpiresAt) {
		exp = e.ExpiresAt
	}
	raw, err := json.Marshal(linkPayload{Tenant: tenantUUID, Export: e.UUID, Expiry: exp.Unix()})
	if err != nil {
		return Link{}, err
	}
	tok := base64.RawURLEncoding.EncodeToString(raw) + "." + base64.RawURLEncoding.EncodeToString(s.sign(raw))
	tenantID, _ := db.TenantID(ctx)
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{ActorType: "staff", ActorID: who.StaffID, Action: "export.link_issued",
			Entity: "tenant_export", EntityID: e.ID, IP: who.IP, Detail: map[string]any{"export": e.UUID, "expires_at": exp.UTC().Format(time.RFC3339)}})
	})
	if err != nil {
		return Link{}, err
	}
	return Link{Token: tok, ExpiresAt: exp.UTC()}, nil
}

// parseLink checks a token and returns its payload. Any problem is ErrBadLink.
func (s *Service) parseLink(token string) (linkPayload, error) {
	var p linkPayload
	if len(s.LinkSecret) == 0 {
		return p, ErrBadLink
	}
	a, b, ok := cut(token, '.')
	if !ok {
		return p, ErrBadLink
	}
	raw, err := base64.RawURLEncoding.DecodeString(a)
	if err != nil {
		return p, ErrBadLink
	}
	sig, err := base64.RawURLEncoding.DecodeString(b)
	if err != nil || !hmac.Equal(sig, s.sign(raw)) {
		return p, ErrBadLink
	}
	if json.Unmarshal(raw, &p) != nil || p.Tenant == "" || p.Export == "" || !s.now().Before(time.Unix(p.Expiry, 0)) {
		return p, ErrBadLink
	}
	return p, nil
}

func cut(s string, sep byte) (string, string, bool) {
	for i := 0; i < len(s); i++ {
		if s[i] == sep {
			return s[:i], s[i+1:], true
		}
	}
	return "", "", false
}

// Download checks the link against the tenant of the request (tenantUUID, resolved from the host) and returns the
// zip. A link for another tenant, a forged or expired one, or one for an export that is gone all fail the same way.
// The download is audited.
func (s *Service) Download(ctx context.Context, tenantUUID, token, ip string) (string, []byte, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return "", nil, db.ErrNoTenant
	}
	p, err := s.parseLink(token)
	if err != nil || p.Tenant != tenantUUID {
		return "", nil, ErrBadLink
	}
	row, err := s.row(ctx, tenantID, p.Export)
	if err != nil {
		return "", nil, ErrBadLink
	}
	now := s.now()
	if row.Status != StatusCompleted || row.ObjectKey == nil || !now.Before(row.ExpiresAt) {
		return "", nil, ErrBadLink
	}
	blob, err := s.Store.Get(ctx, *row.ObjectKey)
	if err != nil {
		if errors.Is(err, archive.ErrNotFound) {
			return "", nil, ErrBadLink
		}
		return "", nil, err
	}
	zipBytes, err := OpenBlob(s.Keys, ObjectAAD("export", tenantUUID, *row.ObjectKey), blob)
	if err != nil {
		return "", nil, fmt.Errorf("backup: open export %s: %w", row.Uuid, err)
	}
	var by int64
	if row.RequestedBy != nil {
		by = *row.RequestedBy
	}
	at, actor := "system", int64(0)
	if by > 0 {
		at, actor = "staff", by
	}
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{ActorType: at, ActorID: actor, Action: "export.downloaded",
			Entity: "tenant_export", EntityID: row.ID, IP: ip, Detail: map[string]any{"export": row.Uuid}})
	})
	if err != nil {
		return "", nil, err
	}
	return fmt.Sprintf("export-%s.zip", row.ExportDate.Format("2006-01-02")), zipBytes, nil
}

func (s *Service) row(ctx context.Context, tenantID int64, id string) (backupdb.TenantExport, error) {
	var r backupdb.TenantExport
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) (err error) {
		r, err = backupdb.New(tx).ExportByUUID(ctx, backupdb.ExportByUUIDParams{TenantID: tenantID, Uuid: id})
		return err
	})
	return r, err
}
