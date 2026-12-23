package changelog

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/changelogdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
)

const (
	// DefaultMaxTx is how many finished transactions one batch ships.
	DefaultMaxTx = 5000
	// DefaultMaxBatches bounds one run, so a long backlog is shipped over several runs and a run always ends.
	DefaultMaxBatches = 20
	// DefaultLagAlert is how far behind shipping may fall before the job raises an alert.
	DefaultLagAlert = time.Hour
	// tenantKeyID names the tenant archive key inside a file. The master key that seals the tenant key is recorded in
	// changelog.tenant_keys.
	tenantKeyID = "tenant"
)

// ErrVerify is returned when an archive file read back does not match what was written. Nothing is recorded and the
// watermark stays, so the next run ships the same entries again.
var ErrVerify = errors.New("changelog: archive file did not verify")

// Shipper is the changelog.ship job: it copies finished change log entries to the archive as one encrypted file per
// tenant and month, reads each file back to check it, and then records the files and moves the watermark in one
// transaction. With HotMonths set, the loop also drops old months that are safely in the archive (retention.go).
type Shipper struct {
	DB    *db.Pool
	Store archive.Store
	// Keys are the master keys that seal each tenant's archive key (CHANGELOG_MASTER_KEYS).
	Keys *secretbox.Keyring
	Log  *slog.Logger

	MaxTx      int           // transactions per batch; DefaultMaxTx when zero
	MaxBatches int           // batches per run; DefaultMaxBatches when zero
	LagAlert   time.Duration // DefaultLagAlert when zero
	Now        func() time.Time
	// HotMonths is how many months before the current one stay in the database; 0 keeps everything.
	HotMonths int

	lastDrop time.Time // only the Run goroutine touches it

	mu         sync.Mutex
	tenantKeys map[int64]*secretbox.Keyring
}

// ShipResult says what one run did.
type ShipResult struct {
	Entries int
	Files   int
	// Watermark is the highest shipped transaction id after the run.
	Watermark int64
}

// File is one verified archive file, as changelog.shipments records it.
type File struct {
	TenantID   int64     `json:"tenant_id"`
	Month      string    `json:"month"` // first day, YYYY-MM-01
	TxIDFrom   int64     `json:"txid_from"`
	TxIDTo     int64     `json:"txid_to"`
	RowCount   int       `json:"row_count"`
	SizeBytes  int       `json:"size_bytes"`
	SHA256     string    `json:"sha256"`
	ObjectKey  string    `json:"object_key"`
	VerifiedAt time.Time `json:"verified_at"`
}

func (s *Shipper) log() *slog.Logger {
	if s.Log != nil {
		return s.Log
	}
	return slog.Default()
}

func (s *Shipper) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// ObjectKey is where a tenant's file for a month and transaction range lives. Every tenant has its own folder, so its
// history can be listed, exported or deleted on its own. Platform rows (tenant 0) live under "platform".
func ObjectKey(tenantUUID string, month time.Time, from, to int64) string {
	return fmt.Sprintf("changelog/%s/%04d/%02d/%020d-%020d.jsonl.zst.enc", tenantUUID, month.Year(), int(month.Month()), from, to)
}

// Ship runs batches until nothing finished is left to ship or the run's batch limit is reached.
func (s *Shipper) Ship(ctx context.Context) (ShipResult, error) {
	if s.Store == nil || s.Keys == nil {
		return ShipResult{}, errors.New("changelog: shipping needs an archive store and master keys")
	}
	ctx = db.WithActor(ctx, db.Actor{Kind: db.ActorSystem, Ref: "changelog.ship"})
	maxTx, maxBatches := s.MaxTx, s.MaxBatches
	if maxTx <= 0 {
		maxTx = DefaultMaxTx
	}
	if maxBatches <= 0 {
		maxBatches = DefaultMaxBatches
	}
	var res ShipResult
	for i := 0; i < maxBatches; i++ {
		n, files, wm, err := s.shipBatch(ctx, maxTx)
		res.Watermark = wm
		if err != nil {
			return res, err
		}
		res.Entries += n
		res.Files += files
		if n == 0 || ctx.Err() != nil {
			break
		}
	}
	return res, nil
}

// shipBatch ships one batch: read, write and verify every file, then record them all with the new watermark.
func (s *Shipper) shipBatch(ctx context.Context, maxTx int) (entries, files int, watermark int64, err error) {
	var rows []changelogdb.ShipBatchRow
	err = s.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := changelogdb.New(tx)
		var err error
		if watermark, err = q.ShipWatermark(ctx); err != nil {
			return err
		}
		rows, err = q.ShipBatch(ctx, changelogdb.ShipBatchParams{AfterTxid: watermark, MaxTx: int32(maxTx)})
		return err
	})
	if err != nil {
		return 0, 0, watermark, fmt.Errorf("changelog: read entries to ship: %w", err)
	}
	if len(rows) == 0 {
		return 0, 0, watermark, nil
	}

	type group struct {
		tenantID   int64
		tenantUUID string
		month      time.Time
		entries    []Entry
	}
	groups := map[string]*group{}
	var next int64
	for _, r := range rows {
		m := r.CreatedAt.UTC()
		month := time.Date(m.Year(), m.Month(), 1, 0, 0, 0, 0, time.UTC)
		k := strconv.FormatInt(r.TenantID, 10) + "/" + month.Format("2006-01")
		g := groups[k]
		if g == nil {
			g = &group{tenantID: r.TenantID, tenantUUID: r.TenantUuid, month: month}
			groups[k] = g
		}
		g.entries = append(g.entries, Entry{
			ID: r.ID, TenantID: r.TenantID, Table: r.TableName, RowKey: r.RowKey, Op: r.Op, RowVersion: r.RowVersion,
			Data: json.RawMessage(r.Data), ActorKind: r.ActorKind, ActorRef: r.ActorRef, RequestID: r.RequestID,
			TxID: r.Txid, SchemaVersion: r.SchemaVersion, CreatedAt: r.CreatedAt.UTC(),
		})
		if r.Txid > next {
			next = r.Txid
		}
	}
	names := make([]string, 0, len(groups))
	for k := range groups {
		names = append(names, k)
	}
	sort.Strings(names)

	var shipped []File
	for _, k := range names {
		g := groups[k]
		f, err := s.writeFile(ctx, g.tenantID, g.tenantUUID, g.month, g.entries)
		if err != nil {
			return 0, 0, watermark, err
		}
		shipped = append(shipped, f)
	}

	filesJSON, err := json.Marshal(shipped)
	if err != nil {
		return 0, 0, watermark, err
	}
	err = s.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := changelogdb.New(tx).RecordShipments(ctx, changelogdb.RecordShipmentsParams{
			PrevTxid: watermark, NextTxid: next, Files: filesJSON})
		return err
	})
	if err != nil {
		return 0, 0, watermark, fmt.Errorf("changelog: record shipments: %w", err)
	}
	return len(rows), len(shipped), next, nil
}

// writeFile seals one file, stores it, reads it back and checks the bytes and the entries.
func (s *Shipper) writeFile(ctx context.Context, tenantID int64, tenantUUID string, month time.Time, entries []Entry) (File, error) {
	key, err := s.tenantKey(ctx, tenantID, tenantUUID)
	if err != nil {
		return File{}, err
	}
	from, to := entries[0].TxID, entries[len(entries)-1].TxID
	objectKey := ObjectKey(tenantUUID, month, from, to)
	body, err := SealFile(key, tenantUUID, objectKey, entries)
	if err != nil {
		return File{}, fmt.Errorf("changelog: seal %s: %w", objectKey, err)
	}
	sum := sha256.Sum256(body)
	if err := s.Store.Put(ctx, objectKey, body); err != nil {
		return File{}, fmt.Errorf("changelog: store %s: %w", objectKey, err)
	}
	back, err := s.Store.Get(ctx, objectKey)
	if err != nil {
		return File{}, fmt.Errorf("changelog: read back %s: %w", objectKey, err)
	}
	if got := sha256.Sum256(back); got != sum {
		s.log().ErrorContext(ctx, "ALERT change log archive file changed between write and read back", "object", objectKey)
		return File{}, fmt.Errorf("%w: %s: checksum differs", ErrVerify, objectKey)
	}
	opened, err := OpenFile(key, tenantUUID, objectKey, back)
	if err != nil || len(opened) != len(entries) || opened[0].ID != entries[0].ID || opened[len(opened)-1].ID != entries[len(entries)-1].ID {
		s.log().ErrorContext(ctx, "ALERT change log archive file does not open to the entries written", "object", objectKey, "error", err)
		return File{}, fmt.Errorf("%w: %s: content differs", ErrVerify, objectKey)
	}
	return File{
		TenantID: tenantID, Month: month.Format("2006-01-02"), TxIDFrom: from, TxIDTo: to, RowCount: len(entries),
		SizeBytes: len(body), SHA256: hex.EncodeToString(sum[:]), ObjectKey: objectKey, VerifiedAt: s.now(),
	}, nil
}

// tenantKeyAAD binds a sealed tenant archive key to its tenant.
func tenantKeyAAD(tenantID int64) []byte {
	return []byte("changelog-tenant-key:" + strconv.FormatInt(tenantID, 10))
}

// tenantKey returns the tenant's archive key, creating it the first time. The key is sealed by the master keys and
// kept in changelog.tenant_keys; the open key stays in this process's memory only.
func (s *Shipper) tenantKey(ctx context.Context, tenantID int64, tenantUUID string) (*secretbox.Keyring, error) {
	// The lock covers the cache only, never the database: two runs that miss together both read (or create, through
	// put_tenant_key, the same) key and keep the first one cached.
	s.mu.Lock()
	k, ok := s.tenantKeys[tenantID]
	s.mu.Unlock()
	if ok {
		return k, nil
	}
	var stored changelogdb.TenantKeyRow
	err := s.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := changelogdb.New(tx)
		var err error
		stored, err = q.TenantKey(ctx, tenantID)
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		raw := make([]byte, secretbox.KeySize)
		if _, err := rand.Read(raw); err != nil {
			return err
		}
		sealed, err := s.Keys.Seal(raw, tenantKeyAAD(tenantID))
		clear(raw)
		if err != nil {
			return err
		}
		put, err := q.PutTenantKey(ctx, changelogdb.PutTenantKeyParams{
			TenantID: tenantID, KeyID: sealed.KeyID, WrappedDek: sealed.WrappedDEK, Ciphertext: sealed.Ciphertext})
		stored = changelogdb.TenantKeyRow(put)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("changelog: archive key of tenant %s: %w", tenantUUID, err)
	}
	raw, err := s.Keys.Open(secretbox.Sealed{KeyID: stored.KeyID, WrappedDEK: stored.WrappedDek, Ciphertext: stored.Ciphertext},
		tenantKeyAAD(tenantID))
	if err != nil {
		return nil, fmt.Errorf("changelog: open archive key of tenant %s: %w", tenantUUID, err)
	}
	k, err = secretbox.NewKeyring(map[string][]byte{tenantKeyID: raw}, tenantKeyID)
	clear(raw)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if cached, ok := s.tenantKeys[tenantID]; ok {
		return cached, nil
	}
	if s.tenantKeys == nil {
		s.tenantKeys = map[int64]*secretbox.Keyring{}
	}
	s.tenantKeys[tenantID] = k
	return k, nil
}

// TenantKey returns a tenant's archive key, to open its files (replay and export use it). It never creates one.
func (s *Shipper) TenantKey(ctx context.Context, tenantID int64) (*secretbox.Keyring, error) {
	var stored changelogdb.TenantKeyRow
	err := s.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		stored, err = changelogdb.New(tx).TenantKey(ctx, tenantID)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("changelog: archive key of tenant %d: %w", tenantID, err)
	}
	raw, err := s.Keys.Open(secretbox.Sealed{KeyID: stored.KeyID, WrappedDEK: stored.WrappedDek, Ciphertext: stored.Ciphertext},
		tenantKeyAAD(tenantID))
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	return secretbox.NewKeyring(map[string][]byte{tenantKeyID: raw}, tenantKeyID)
}

// checkLag raises an alert when the oldest unshipped entry is older than the alert limit.
func (s *Shipper) checkLag(ctx context.Context) {
	limit := s.LagAlert
	if limit <= 0 {
		limit = DefaultLagAlert
	}
	var secs float64
	err := s.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		secs, err = changelogdb.New(tx).ShipLagSeconds(ctx)
		return err
	})
	if err != nil {
		s.log().ErrorContext(ctx, "change log shipping lag check failed", "error", err)
		return
	}
	if secs >= 0 && time.Duration(secs*float64(time.Second)) > limit {
		s.log().ErrorContext(ctx, "ALERT change log shipping is behind", "oldest_unshipped_seconds", int64(secs),
			"limit_seconds", int64(limit.Seconds()))
	}
}

// Run ships at once and then every interval until ctx ends. Errors are logged; the next run tries again.
func (s *Shipper) Run(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		res, err := s.Ship(ctx)
		switch {
		case err != nil && ctx.Err() == nil:
			s.log().ErrorContext(ctx, "change log shipping failed", "error", err)
		case res.Files > 0:
			s.log().InfoContext(ctx, "change log shipped", "entries", res.Entries, "files", res.Files, "watermark", res.Watermark)
		}
		if ctx.Err() == nil {
			s.checkLag(ctx)
			s.dropOld(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
