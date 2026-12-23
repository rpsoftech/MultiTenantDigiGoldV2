package changelog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/changelogdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

// dropEvery is how often the shipping loop looks for a month to drop. A month that fails its checks is read back from
// the archive on every look, so it is not looked at on every shipping run.
const dropEvery = time.Hour

// Dropped is one month removed from the database.
type Dropped struct {
	Month   time.Time
	Entries int64
	Files   int
}

// DropShipped removes from the database the months older than the current one and the HotMonths before it, once every
// entry of them is in the archive. Each archive file of a month is read back and opened first; the database then
// checks that those files are all of the month's files and hold as many entries per tenant as the partition. A month
// that fails a check stays and is reported; later months are still tried. A month another worker is dropping is left
// to that worker. HotMonths below 1 drops nothing.
func (s *Shipper) DropShipped(ctx context.Context) ([]Dropped, error) {
	if s.HotMonths < 1 {
		return nil, nil
	}
	if s.HotMonths > math.MaxInt32 {
		// The database takes a 32 bit number: a larger one would wrap round and could keep far less than asked.
		return nil, fmt.Errorf("changelog: HotMonths %d is too large", s.HotMonths)
	}
	if s.Store == nil || s.Keys == nil {
		return nil, errors.New("changelog: dropping months needs an archive store and master keys")
	}
	ctx = db.WithActor(ctx, db.Actor{Kind: db.ActorSystem, Ref: "changelog.ship"})
	var months []time.Time
	err := s.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		months, err = changelogdb.New(tx).DroppableMonths(ctx, int32(s.HotMonths))
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("changelog: list months to drop: %w", err)
	}
	var out []Dropped
	var errs []error
	for _, m := range months {
		if ctx.Err() != nil {
			break
		}
		d, err := s.dropMonth(ctx, m)
		if errors.Is(err, errOtherWorker) {
			continue
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("changelog: keep month %s: %w", m.Format("2006-01"), err))
			continue
		}
		out = append(out, d)
	}
	return out, errors.Join(errs...)
}

// errOtherWorker means another worker is dropping the month, or already has.
var errOtherWorker = errors.New("changelog: another worker has this month")

func (s *Shipper) dropMonth(ctx context.Context, month time.Time) (Dropped, error) {
	var files []changelogdb.MonthShipmentsRow
	err := s.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		files, err = changelogdb.New(tx).MonthShipments(ctx, month)
		return err
	})
	if err != nil {
		return Dropped{}, err
	}
	verified := make([]int64, 0, len(files))
	for _, f := range files {
		if err := s.checkStored(ctx, f); err != nil {
			return Dropped{}, err
		}
		verified = append(verified, f.ID)
	}
	d := Dropped{Month: month, Files: len(files)}
	err = s.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		d.Entries, err = changelogdb.New(tx).DropMonth(ctx, changelogdb.DropMonthParams{
			Month: month, KeepMonths: int32(s.HotMonths), Verified: verified})
		return err
	})
	if err == nil && d.Entries < 0 {
		err = errOtherWorker
	}
	return d, err
}

// checkStored reads one archive file back and checks that it is still the file recorded and still opens.
func (s *Shipper) checkStored(ctx context.Context, f changelogdb.MonthShipmentsRow) error {
	body, err := s.Store.Get(ctx, f.ObjectKey)
	if err != nil {
		return fmt.Errorf("%w: read %s: %w", ErrVerify, f.ObjectKey, err)
	}
	sum := sha256.Sum256(body)
	if int64(len(body)) != f.SizeBytes || hex.EncodeToString(sum[:]) != f.Sha256 {
		return fmt.Errorf("%w: %s: size or checksum differs", ErrVerify, f.ObjectKey)
	}
	// changelog/<tenant uuid or platform>/<yyyy>/<mm>/<file>
	parts := strings.Split(f.ObjectKey, "/")
	if len(parts) != 5 || parts[0] != "changelog" {
		return fmt.Errorf("%w: %s: unexpected name", ErrVerify, f.ObjectKey)
	}
	key, err := s.TenantKey(ctx, f.TenantID)
	if err != nil {
		return fmt.Errorf("%w: %s: %w", ErrVerify, f.ObjectKey, err)
	}
	entries, err := OpenFile(key, parts[1], f.ObjectKey, body)
	if err != nil {
		return fmt.Errorf("%w: %s: does not open: %w", ErrVerify, f.ObjectKey, err)
	}
	if len(entries) != int(f.RowCount) {
		return fmt.Errorf("%w: %s: holds %d entries, recorded %d", ErrVerify, f.ObjectKey, len(entries), f.RowCount)
	}
	for _, e := range entries {
		if e.TenantID != f.TenantID {
			return fmt.Errorf("%w: %s: holds an entry of another tenant", ErrVerify, f.ObjectKey)
		}
	}
	return nil
}

// dropOld is DropShipped for the shipping loop: at most every dropEvery, with what happened logged.
func (s *Shipper) dropOld(ctx context.Context) {
	if s.HotMonths < 1 || s.now().Sub(s.lastDrop) < dropEvery {
		return
	}
	s.lastDrop = s.now()
	dropped, err := s.DropShipped(ctx)
	for _, d := range dropped {
		s.log().InfoContext(ctx, "change log month dropped from the database", "month", d.Month.Format("2006-01"),
			"entries", d.Entries, "files", d.Files)
	}
	if err != nil && ctx.Err() == nil {
		s.log().ErrorContext(ctx, "ALERT change log month not dropped", "error", err)
	}
}
