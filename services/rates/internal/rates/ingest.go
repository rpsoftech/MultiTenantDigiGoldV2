package rates

import (
	"context"
	"fmt"
	"time"
)

// Publisher receives every accepted rate.
type Publisher interface {
	Publish(ctx context.Context, r Rate, m Market)
}

// Ingestor validates vendor rates, caches them and hands them to the publisher.
type Ingestor struct {
	Store Store
	Cal   Calendar
	Pub   Publisher
	Now   func() time.Time
}

func (i *Ingestor) now() time.Time {
	if i.Now != nil {
		return i.Now()
	}
	return time.Now()
}

// MarketNow computes the current market state, including holidays added at runtime.
func (i *Ingestor) MarketNow(ctx context.Context) (Market, error) {
	extra, err := i.Store.Holidays(ctx)
	if err != nil {
		return Market{}, err
	}
	return i.Cal.Status(i.now(), extra), nil
}

// Ingest accepts one rate. A rate older than the stored one is refused so a late retry cannot roll prices back.
// An equal timestamp is accepted so a retry is idempotent.
func (i *Ingestor) Ingest(ctx context.Context, r Rate) error {
	now := i.now()
	r.AsOf = r.AsOf.UTC()
	if r.AsOf.IsZero() {
		r.AsOf = now.UTC()
	}
	if err := r.Validate(now); err != nil {
		return err
	}
	cur, ok, err := i.Store.Latest(ctx, r.Metal)
	if err != nil {
		return err
	}
	if ok && r.AsOf.Before(cur.AsOf) {
		return fmt.Errorf("%w: %s < %s", ErrOlder, r.AsOf.Format(time.RFC3339), cur.AsOf.Format(time.RFC3339))
	}
	m, err := i.MarketNow(ctx)
	if err != nil {
		return err
	}
	if err := i.Store.Save(ctx, r); err != nil {
		return err
	}
	if err := i.Store.SaveMarket(ctx, m); err != nil {
		return err
	}
	if i.Pub != nil {
		i.Pub.Publish(ctx, r, m)
	}
	return nil
}
