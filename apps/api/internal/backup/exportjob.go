package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/backup/backupdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
)

// ExportTick is what one pass of the export job did.
type ExportTick struct {
	Tenants, Queued, Built, Failed, Expired int
}

// ExportObjectKey is where an export's zip lives. Each tenant has its own folder.
func ExportObjectKey(tenantUUID, exportUUID string, day time.Time) string {
	return fmt.Sprintf("exports/%s/%04d/%02d/%s.zip.enc", tenantUUID, day.Year(), int(day.Month()), exportUUID)
}

type tenantRef struct {
	ID   int64
	UUID string
	// Nightly is false once a lapsed tenant is past its export date: nothing new is queued for it.
	Nightly bool
}

func (s *Service) tenants(ctx context.Context) ([]tenantRef, error) {
	var out []tenantRef
	err := s.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := backupdb.New(tx)
		if err := q.SetExportScan(ctx); err != nil {
			return err
		}
		rows, err := q.ListExportTenants(ctx)
		for _, r := range rows {
			t := tenancy.Tenant{Status: tenancy.Status(r.Status), ExportUntil: r.ExportUntil}
			out = append(out, tenantRef{r.ID, r.Uuid, t.Status == tenancy.StatusActive || t.ExportOpen(s.now())})
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("backup: list tenants: %w", err)
	}
	return out, nil
}

// ExportTick queues the nightly export of every active and lapsed tenant (once per IST day, after 01:00 IST), builds every
// pending export, and removes the objects of exports that expired. A second call, or a second worker, changes
// nothing that is done: the nightly row is unique per tenant and day, and only a pending export is completed.
// One tenant's failure never stops the others.
func (s *Service) ExportTick(ctx context.Context) (ExportTick, error) {
	var res ExportTick
	if s.Store == nil || s.Keys == nil || s.DB == nil {
		return res, errors.New("backup: exports need a database, a store and master keys")
	}
	ts, err := s.tenants(ctx)
	if err != nil {
		return res, err
	}
	for _, t := range ts {
		if ctx.Err() != nil {
			return res, ctx.Err()
		}
		res.Tenants++
		tctx := db.WithActor(db.WithTenantID(ctx, t.ID), db.Actor{Kind: db.ActorSystem, Ref: exportJob})
		if err := s.tenantPass(tctx, t, &res); err != nil {
			// tenantPass has counted what failed; this only reports it.
			s.log().ErrorContext(ctx, "ALERT export pass failed", "job", exportJob, "tenant", t.UUID, "error", err)
		}
	}
	return res, nil
}

func (s *Service) tenantPass(ctx context.Context, t tenantRef, res *ExportTick) error {
	now := s.now()
	if t.Nightly && now.In(ist).Hour() >= nightlyAfterHour {
		day := istDay(now)
		err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			_, err := backupdb.New(tx).InsertExport(ctx, backupdb.InsertExportParams{TenantID: t.ID, Kind: KindNightly, ExportDate: day,
				IdempotencyKey: "nightly-" + day.Format("2006-01-02"), CreatedAt: now, ExpiresAt: now.Add(s.nightlyTTL())})
			if errors.Is(err, pgx.ErrNoRows) {
				return nil // already queued today
			}
			if err == nil {
				res.Queued++
			}
			return err
		})
		if err != nil {
			res.Failed++
			return err
		}
	}
	var pending []backupdb.TenantExport
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) (err error) {
		pending, err = backupdb.New(tx).PendingExports(ctx, backupdb.PendingExportsParams{TenantID: t.ID, MaxRows: pendingBatch})
		return err
	})
	if err != nil {
		res.Failed++
		return err
	}
	var errs []error
	for _, p := range pending {
		built, err := s.buildOne(ctx, t, p)
		switch {
		case err != nil:
			res.Failed++
			errs = append(errs, err)
		case !built:
			res.Failed++ // the build failed for good and the export is marked failed
		default:
			res.Built++
		}
	}
	n, err := s.expire(ctx, t)
	res.Expired += n
	if err != nil {
		res.Failed++
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// buildOne builds, seals and stores one export, then marks it completed. A build error marks it failed with a short
// code; a store error leaves it pending so the next tick tries again.
func (s *Service) buildOne(ctx context.Context, t tenantRef, p backupdb.TenantExport) (_ bool, err error) {
	built, err := s.Build(ctx, t.UUID)
	if err != nil {
		code := "build_failed"
		if errors.Is(err, ErrTooLarge) {
			code = "too_large"
		}
		s.log().ErrorContext(ctx, "ALERT export build failed", "job", exportJob, "tenant", t.UUID, "export", p.Uuid, "code", code, "error", err)
		return false, s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			_, err := backupdb.New(tx).FailExport(ctx, backupdb.FailExportParams{TenantID: t.ID, ID: p.ID, FailureCode: &code})
			return err
		})
	}
	key := ExportObjectKey(t.UUID, p.Uuid, p.ExportDate)
	blob, err := SealBlob(s.Keys, ObjectAAD("export", t.UUID, key), built.Zip)
	if err != nil {
		return false, fmt.Errorf("backup: seal export: %w", err)
	}
	if err := s.Store.Put(ctx, key, blob); err != nil {
		return false, fmt.Errorf("backup: put export: %w", err)
	}
	// Read it back and check it, like the change log archive does, before the register says it exists.
	back, err := s.Store.Get(ctx, key)
	if err != nil {
		return false, fmt.Errorf("backup: verify export: %w", err)
	}
	plain, err := OpenBlob(s.Keys, ObjectAAD("export", t.UUID, key), back)
	if err != nil || sum(plain) != sum(built.Zip) {
		return false, fmt.Errorf("backup: export did not verify")
	}
	rows, err := json.Marshal(built.Rows)
	if err != nil {
		return false, err
	}
	size, digest, done := int64(len(blob)), sum(built.Zip), s.now()
	return true, s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		_, err := backupdb.New(tx).CompleteExport(ctx, backupdb.CompleteExportParams{TenantID: t.ID, ID: p.ID, ObjectKey: &key,
			SizeBytes: &size, Sha256: &digest, TableRows: rows, CompletedAt: &done})
		if errors.Is(err, pgx.ErrNoRows) {
			return nil // another worker completed it first
		}
		return err
	})
}

// expire removes the objects of exports past their expiry and marks them expired.
func (s *Service) expire(ctx context.Context, t tenantRef) (int, error) {
	var due []backupdb.TenantExport
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) (err error) {
		due, err = backupdb.New(tx).DueForExpiry(ctx, backupdb.DueForExpiryParams{TenantID: t.ID, Now: s.now(), MaxRows: 100})
		return err
	})
	if err != nil {
		return 0, err
	}
	n := 0
	for _, d := range due {
		if d.ObjectKey != nil {
			if err := s.Store.Delete(ctx, *d.ObjectKey); err != nil && !errors.Is(err, archive.ErrNotFound) {
				return n, fmt.Errorf("backup: delete export object: %w", err)
			}
		}
		err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
			_, err := backupdb.New(tx).ExpireExport(ctx, backupdb.ExpireExportParams{TenantID: t.ID, ID: d.ID})
			return err
		})
		if err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

// RunExports calls ExportTick at once and then every interval until ctx ends. Errors are logged; the next tick tries again.
func (s *Service) RunExports(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = 15 * time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		res, err := s.ExportTick(ctx)
		if err == nil && res.Failed == 0 && s.AfterExports != nil {
			s.AfterExports(ctx)
		}
		if err != nil {
			s.log().ErrorContext(ctx, "ALERT export tick failed", "job", exportJob, "error", err)
		} else if res.Queued+res.Built+res.Expired > 0 {
			s.log().InfoContext(ctx, "export tick", "job", exportJob, "tenants", res.Tenants, "queued", res.Queued, "built", res.Built, "expired", res.Expired, "failed", res.Failed)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
