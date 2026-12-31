package backup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
)

// Tier is how long a backup is kept.
type Tier string

// The three tiers. A backup taken in an hour that starts a new month is also the monthly one, and the first of a
// year is also the yearly one.
const (
	Hourly  Tier = "hourly"
	Monthly Tier = "monthly"
	Yearly  Tier = "yearly"
)

// Defaults for the retention of each tier. Yearly backups are kept for ever: they are the long memory.
const (
	DefaultKeepHourly  = 48
	DefaultKeepMonthly = 24
)

const (
	backupJob  = "backup.run"
	dumpSuffix = ".dump.enc"
)

// Service takes, keeps and checks database backups.
type Service struct {
	// DB is needed by the tenant exports only.
	DB       *db.Pool
	Dumper   Dumper
	Restorer Restorer
	Store    archive.Store
	Keys     *secretbox.Keyring
	Log      *slog.Logger
	// LinkSecret signs download links (BACKUP_LINK_SECRET). Without it no link can be issued or opened.
	LinkSecret []byte
	// LinkTTL is how long a download link works; DefaultLinkTTL when zero.
	LinkTTL time.Duration
	// OnDemandTTL and NightlyTTL are how long an export object is kept; the defaults apply when zero.
	OnDemandTTL, NightlyTTL time.Duration
	// MaxPending caps the exports one tenant may have waiting; DefaultMaxPending when zero.
	MaxPending int
	// MaxExportRows caps one table of one export; DefaultMaxExportRows when zero.
	MaxExportRows int

	// KeepHourly and KeepMonthly are how many of each tier are kept; the defaults apply when zero. Yearly is never pruned.
	KeepHourly, KeepMonthly int
	Now                     func() time.Time

	// AfterBackup and AfterExports, when set, are called by the run loops after a pass in which nothing failed.
	AfterBackup, AfterExports func(context.Context)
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

// Key is where the backup of a tier for the period that holds t lives. Times are UTC.
func Key(tier Tier, t time.Time) string {
	t = t.UTC()
	switch tier {
	case Monthly:
		return fmt.Sprintf("backups/monthly/%04d/%02d%s", t.Year(), int(t.Month()), dumpSuffix)
	case Yearly:
		return fmt.Sprintf("backups/yearly/%04d%s", t.Year(), dumpSuffix)
	}
	return fmt.Sprintf("backups/hourly/%04d/%02d/%02d/%02d%s", t.Year(), int(t.Month()), t.Day(), t.Hour(), dumpSuffix)
}

// RunResult says what one Run did.
type RunResult struct {
	Dumped  bool     // a dump was taken
	Written []string // keys written
	Pruned  []string // keys removed by retention
}

// Run takes a backup when the current hour, month or year has none yet, and applies retention. It is safe to call
// as often as you like and from several workers: a period that already has its object is left alone, and a rare
// double write replaces the object with an equal one. Nothing is pruned unless every write of the run succeeded, so
// a failing store never costs the old backups.
func (s *Service) Run(ctx context.Context) (RunResult, error) {
	var res RunResult
	if s.Dumper == nil || s.Store == nil || s.Keys == nil {
		return res, errors.New("backup: needs a dumper, a store and master keys")
	}
	now := s.now()
	var todo []string
	for _, tier := range []Tier{Hourly, Monthly, Yearly} {
		key := Key(tier, now)
		ok, err := s.Store.Exists(ctx, key)
		if err != nil {
			return res, fmt.Errorf("backup: check %s: %w", key, err)
		}
		if !ok {
			todo = append(todo, key)
		}
	}
	if len(todo) > 0 {
		dump, err := s.Dumper.Dump(ctx)
		if err != nil {
			return res, err
		}
		res.Dumped = true
		for _, key := range todo {
			blob, err := SealBlob(s.Keys, ObjectAAD("backup", "platform", key), dump)
			if err != nil {
				return res, fmt.Errorf("backup: seal: %w", err)
			}
			if err := s.Store.Put(ctx, key, blob); err != nil {
				return res, fmt.Errorf("backup: put %s: %w", key, err)
			}
			res.Written = append(res.Written, key)
		}
	}
	pruned, err := s.prune(ctx)
	res.Pruned = pruned
	return res, err
}

// prune keeps the newest KeepHourly hourly and KeepMonthly monthly backups. Keys sort by time, so the oldest come first.
func (s *Service) prune(ctx context.Context) ([]string, error) {
	var out []string
	for _, p := range []struct {
		prefix string
		keep   int
		def    int
	}{{"backups/hourly/", s.KeepHourly, DefaultKeepHourly}, {"backups/monthly/", s.KeepMonthly, DefaultKeepMonthly}} {
		keep := p.keep
		if keep <= 0 {
			keep = p.def
		}
		keys, err := s.Store.List(ctx, p.prefix)
		if err != nil {
			return out, fmt.Errorf("backup: list %s: %w", p.prefix, err)
		}
		var dumps []string
		for _, k := range keys {
			if strings.HasSuffix(k, dumpSuffix) {
				dumps = append(dumps, k)
			}
		}
		sort.Strings(dumps)
		for len(dumps) > keep {
			if err := s.Store.Delete(ctx, dumps[0]); err != nil && !errors.Is(err, archive.ErrNotFound) {
				return out, fmt.Errorf("backup: delete %s: %w", dumps[0], err)
			}
			out = append(out, dumps[0])
			dumps = dumps[1:]
		}
	}
	return out, nil
}

// Latest returns the key of the newest backup of a tier, or "" when there is none.
func (s *Service) Latest(ctx context.Context, tier Tier) (string, error) {
	keys, err := s.Store.List(ctx, "backups/"+string(tier)+"/")
	if err != nil {
		return "", err
	}
	best := ""
	for _, k := range keys {
		if strings.HasSuffix(k, dumpSuffix) && k > best {
			best = k
		}
	}
	return best, nil
}

// ErrNoBackup is returned when a restore check finds nothing to check.
var ErrNoBackup = errors.New("backup: no backup to check")

// Verification is the result of a restore check.
type Verification struct {
	Key       string    `json:"key"`
	Entries   int       `json:"entries"`
	SizeBytes int       `json:"size_bytes"`
	SHA256    string    `json:"sha256"`
	CheckedAt time.Time `json:"checked_at"`
	Detail    string    `json:"detail"`
}

// Verify is the restore test: it reads the backup at key back from the store, opens it with the master keys (which
// proves it is intact and was sealed for that key) and has the Restorer restore it into a scratch database.
func (s *Service) Verify(ctx context.Context, key string) (Verification, error) {
	if s.Restorer == nil || s.Store == nil || s.Keys == nil {
		return Verification{}, errors.New("backup: the restore test needs a restorer, a store and master keys")
	}
	blob, err := s.Store.Get(ctx, key)
	if err != nil {
		return Verification{}, fmt.Errorf("backup: read %s: %w", key, err)
	}
	dump, err := OpenBlob(s.Keys, ObjectAAD("backup", "platform", key), blob)
	if err != nil {
		return Verification{}, fmt.Errorf("backup: open %s: %w", key, err)
	}
	rep, err := s.Restorer.Check(ctx, dump)
	if err != nil {
		return Verification{}, err
	}
	return Verification{Key: key, Entries: rep.Entries, SizeBytes: len(dump), SHA256: sum(dump), CheckedAt: s.now(), Detail: rep.Detail}, nil
}

// VerifyLatest runs the restore test on the newest hourly backup, at most once per UTC day: the result is stored
// as a sealed marker, so a restart or a second worker does not repeat it. A failed check leaves no marker, so the
// next tick tries again. It returns ErrNoBackup when no backup exists yet.
func (s *Service) VerifyLatest(ctx context.Context) (Verification, bool, error) {
	if s.Restorer == nil {
		return Verification{}, false, nil
	}
	if s.Store == nil || s.Keys == nil {
		return Verification{}, false, errors.New("backup: the restore test needs a store and master keys")
	}
	marker := fmt.Sprintf("backups/verified/%s.json.enc", s.now().Format("2006-01-02"))
	if done, err := s.Store.Exists(ctx, marker); err != nil {
		return Verification{}, false, err
	} else if done {
		return Verification{}, false, nil
	}
	key, err := s.Latest(ctx, Hourly)
	if err != nil {
		return Verification{}, false, err
	}
	if key == "" {
		return Verification{}, false, ErrNoBackup
	}
	v, err := s.Verify(ctx, key)
	if err != nil {
		return v, false, err
	}
	raw, err := json.Marshal(v)
	if err != nil {
		return v, false, err
	}
	blob, err := SealBlob(s.Keys, ObjectAAD("backup", "platform", marker), raw)
	if err != nil {
		return v, false, err
	}
	return v, true, s.Store.Put(ctx, marker, blob)
}

// Tick runs one pass: backup, retention, restore test. Failures are logged as alerts and returned.
func (s *Service) Tick(ctx context.Context) error {
	var errs []error
	res, err := s.Run(ctx)
	switch {
	case err != nil:
		s.log().ErrorContext(ctx, "ALERT backup failed", "job", backupJob, "error", err)
		errs = append(errs, err)
	case res.Dumped:
		s.log().InfoContext(ctx, "backup written", "job", backupJob, "objects", len(res.Written), "pruned", len(res.Pruned))
	}
	if err == nil {
		v, ran, verr := s.VerifyLatest(ctx)
		switch {
		case errors.Is(verr, ErrNoBackup):
		case verr != nil:
			s.log().ErrorContext(ctx, "ALERT backup restore test failed", "job", backupJob, "key", v.Key, "error", verr)
			errs = append(errs, verr)
		case ran:
			s.log().InfoContext(ctx, "backup restore test passed", "job", backupJob, "key", v.Key, "entries", v.Entries)
		}
	}
	return errors.Join(errs...)
}

// RunLoop calls Tick at once and then every interval until ctx ends.
func (s *Service) RunLoop(ctx context.Context, every time.Duration) {
	if every <= 0 {
		every = 10 * time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if s.Tick(ctx) == nil && s.AfterBackup != nil {
			s.AfterBackup(ctx)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}
