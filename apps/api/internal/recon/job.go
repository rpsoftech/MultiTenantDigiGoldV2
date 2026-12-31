package recon

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/recon/recondb"
)

func sortStrings(s []string) { sort.Strings(s) }

// TickResult counts what one Tick did.
type TickResult struct {
	Tenants int // tenants looked at
	Ran     int // tenant days reconciled
	Wrote   int // reports written (a new version)
	Skipped int // tenant days with no gateway
	Failed  int // tenant days that ended in a failed report or an error
}

// LastClosedDay is the newest business day that is ready to reconcile at now: the day has ended in IST and the
// settle delay has passed.
func (s *Service) LastClosedDay(now time.Time) Day {
	return DayOf(now.Add(-s.delay())).AddDays(-1)
}

type tenantRef struct {
	ID   int64
	UUID string
}

func (s *Service) tenants(ctx context.Context) ([]tenantRef, error) {
	var out []tenantRef
	err := s.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := recondb.New(tx)
		if err := q.SetReconScan(ctx); err != nil {
			return err
		}
		rows, err := q.ListReconTenants(ctx)
		for _, r := range rows {
			out = append(out, tenantRef{r.ID, r.Uuid})
		}
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("recon: list tenants: %w", err)
	}
	return out, nil
}

// due says whether a tenant day still needs a run: it has no report yet, or its latest report is a failed run.
func (s *Service) due(ctx context.Context, tenantID int64, day Day) (bool, error) {
	due := false
	err := s.DB.WithTenantTx(db.WithTenantID(ctx, tenantID), func(ctx context.Context, tx pgx.Tx) error {
		last, err := recondb.New(tx).LatestReportForDay(ctx, recondb.LatestReportForDayParams{TenantID: tenantID, BusinessDate: day.Time()})
		switch {
		case err == nil:
			due = last.Status == StatusFailed
			return nil
		case errors.Is(err, pgx.ErrNoRows):
			due = true
			return nil
		}
		return err
	})
	return due, err
}

// Tick reconciles, for every tenant whatever its status, each closed day of the lookback window that has no finished report. It
// is safe to call as often as you like and from several workers: a second run of the same day writes nothing unless
// the outcome changed. One tenant's failure never stops the others.
func (s *Service) Tick(ctx context.Context) (TickResult, error) {
	var res TickResult
	ts, err := s.tenants(ctx)
	if err != nil {
		return res, err
	}
	last := s.LastClosedDay(s.now())
	for _, t := range ts {
		res.Tenants++
		tctx := db.WithTenantID(ctx, t.ID)
		for i := s.lookback() - 1; i >= 0; i-- {
			day := last.AddDays(-i)
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			need, err := s.due(ctx, t.ID, day)
			if err != nil {
				s.Log.ErrorContext(ctx, "ALERT reconciliation could not check its reports", "tenant", t.UUID, "day", day.String(), "error", err)
				res.Failed++
				continue
			}
			if !need {
				continue
			}
			r, err := s.RunDay(tctx, t.UUID, day)
			if err != nil {
				s.Log.ErrorContext(ctx, "ALERT reconciliation run errored", "tenant", t.UUID, "day", day.String(), "error", err)
				res.Failed++
				continue
			}
			res.Ran++
			if r.Wrote {
				res.Wrote++
			}
			switch r.Report.Status {
			case StatusSkipped:
				res.Skipped++
			case StatusFailed:
				res.Failed++
			}
		}
	}
	return res, nil
}

// Run calls Tick at once and then every interval until ctx ends. Errors are logged; the next tick tries again.
func (s *Service) Run(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = time.Hour
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if res, err := s.Tick(ctx); err != nil {
			s.Log.ErrorContext(ctx, "ALERT reconciliation tick failed", "error", err)
		} else if res.Ran > 0 {
			s.Log.InfoContext(ctx, "reconciliation tick", "tenants", res.Tenants, "ran", res.Ran, "wrote", res.Wrote,
				"skipped", res.Skipped, "failed", res.Failed)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
