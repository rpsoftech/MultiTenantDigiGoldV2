// Package changelog keeps the change log of every logged write (issue #58). The capture itself is a database trigger
// (db/migrations/0014_changelog.sql); this package runs the jobs around it. See docs/changelog.md.
package changelog

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/changelogdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

// MonthsAhead is how many future months always have a partition. The job runs daily, so a stopped worker has about
// three months before entries start landing in the default partition.
const MonthsAhead = 3

// Partitions is the changelog.partitions job: it keeps monthly partitions ahead of time and raises an alert when an
// entry landed in the default partition (a month nobody created).
type Partitions struct {
	DB          *db.Pool
	Log         *slog.Logger
	MonthsAhead int
}

// Ensure creates the missing partitions once and reports how many it made. It also checks the default partition.
func (p *Partitions) Ensure(ctx context.Context) (int, error) {
	ahead := p.MonthsAhead
	if ahead <= 0 {
		ahead = MonthsAhead
	}
	ctx = db.WithActor(ctx, db.Actor{Kind: db.ActorSystem, Ref: "changelog.partitions"})
	var created int32
	var stray bool
	err := p.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := changelogdb.New(tx)
		var err error
		if created, err = q.EnsurePartitions(ctx, int32(ahead)); err != nil {
			return err
		}
		stray, err = q.DefaultPartitionRows(ctx)
		return err
	})
	if err != nil {
		return 0, fmt.Errorf("changelog: ensure partitions: %w", err)
	}
	if stray {
		p.Log.ErrorContext(ctx, "ALERT change log entries in the default partition: a month had no partition")
	}
	return int(created), nil
}

// Run calls Ensure at once and then every interval until ctx ends. Errors are logged; the next run tries again.
func (p *Partitions) Run(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = 24 * time.Hour
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if n, err := p.Ensure(ctx); err != nil {
			p.Log.ErrorContext(ctx, "change log partitions failed", "error", err)
		} else if n > 0 {
			p.Log.InfoContext(ctx, "change log partitions created", "count", n)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
