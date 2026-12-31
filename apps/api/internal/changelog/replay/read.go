package replay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
)

type rowID struct{ table, key string }

// row is what the archive says about one row.
type row struct {
	// seen holds a digest of every version read, to skip a repeated entry and to notice two that differ.
	seen map[int64][sha256.Size]byte
	// last is the highest version read, and data the row after it (nil when it deleted the row).
	last   int64
	data   json.RawMessage
	schema int32
}

type shipment struct {
	tenantID         int64
	objectKey        string
	rowCount         int
	size             int64
	sha256           string
	txidFrom, txidTo int64
}

// state is what the source database says the archive must hold, read in one snapshot.
type state struct {
	shipments []shipment
	versions  map[rowID]int64
	unshipped map[rowID]map[int64]bool
}

func readState(ctx context.Context, tx pgx.Tx) (state, error) {
	st := state{versions: map[rowID]int64{}, unshipped: map[rowID]map[int64]bool{}}
	var filtered bool
	if err := tx.QueryRow(ctx, queries.Q("RLSActive")).Scan(&filtered); err != nil {
		return st, err
	}
	if filtered {
		return st, errors.New("row-level security hides the change log from the source role; connect as its owner")
	}

	rows, err := tx.Query(ctx, queries.Q("Shipments"))
	if err != nil {
		return st, err
	}
	var s shipment
	if _, err := pgx.ForEachRow(rows, []any{&s.tenantID, &s.objectKey, &s.rowCount, &s.size, &s.sha256, &s.txidFrom, &s.txidTo},
		func() error { st.shipments = append(st.shipments, s); return nil }); err != nil {
		return st, err
	}

	var id rowID
	var v int64
	if rows, err = tx.Query(ctx, queries.Q("RowVersions")); err != nil {
		return st, err
	}
	if _, err := pgx.ForEachRow(rows, []any{&id.table, &id.key, &v}, func() error { st.versions[id] = v; return nil }); err != nil {
		return st, err
	}

	if rows, err = tx.Query(ctx, queries.Q("Unshipped")); err != nil {
		return st, err
	}
	_, err = pgx.ForEachRow(rows, []any{&id.table, &id.key, &v}, func() error {
		if st.unshipped[id] == nil {
			st.unshipped[id] = map[int64]bool{}
		}
		st.unshipped[id][v] = true
		return nil
	})
	return st, err
}

// readArchive opens every file of changelog.shipments, checks it and returns what each row ends as.
func readArchive(ctx context.Context, o Options, res *Result) (map[rowID]*row, error) {
	source, err := connectSource(ctx, o.SourceURL)
	if err != nil {
		return nil, err
	}
	defer source.Close()

	var st state
	tx, err := source.Raw().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("replay: read source: %w", err)
	}
	st, err = readState(ctx, tx)
	_ = tx.Rollback(context.WithoutCancel(ctx))
	if err != nil {
		return nil, fmt.Errorf("replay: read source: %w", err)
	}
	if len(st.shipments) == 0 {
		return nil, errors.New("replay: changelog.shipments lists no file")
	}
	for _, u := range st.unshipped {
		res.Unshipped += len(u)
	}

	keys := &changelog.Shipper{DB: source, Keys: o.Keys}
	tenantKeys := map[int64]*secretbox.Keyring{}
	out := map[rowID]*row{}
	for _, s := range st.shipments {
		key := tenantKeys[s.tenantID]
		if key == nil {
			if key, err = keys.TenantKey(ctx, s.tenantID); err != nil {
				return nil, fmt.Errorf("replay: %w", err)
			}
			tenantKeys[s.tenantID] = key
		}
		entries, err := openShipment(ctx, o.Store, key, s)
		if err != nil {
			return nil, err
		}
		res.Files++
		for _, e := range entries {
			added, err := add(out, e)
			if err != nil {
				return nil, fmt.Errorf("%w (%s)", err, s.objectKey)
			}
			if added {
				res.Entries++
			}
		}
	}
	if err := checkComplete(out, st); err != nil {
		return nil, err
	}
	return out, nil
}

// openShipment reads one file and checks it against its record.
func openShipment(ctx context.Context, store archive.Store, key *secretbox.Keyring, s shipment) ([]changelog.Entry, error) {
	body, err := store.Get(ctx, s.objectKey)
	if errors.Is(err, archive.ErrNotFound) {
		return nil, fmt.Errorf("%w: %s", ErrMissingFile, s.objectKey)
	}
	if err != nil {
		return nil, fmt.Errorf("replay: read %s: %w", s.objectKey, err)
	}
	sum := sha256.Sum256(body)
	if int64(len(body)) != s.size || hex.EncodeToString(sum[:]) != s.sha256 {
		return nil, fmt.Errorf("%w: %s: size or checksum differs", ErrBadFile, s.objectKey)
	}
	// changelog/<tenant uuid or platform>/<yyyy>/<mm>/<file>
	parts := strings.Split(s.objectKey, "/")
	if len(parts) != 5 || parts[0] != "changelog" {
		return nil, fmt.Errorf("%w: %s: unexpected name", ErrBadFile, s.objectKey)
	}
	entries, err := changelog.OpenFile(key, parts[1], s.objectKey, body)
	if err != nil {
		return nil, fmt.Errorf("%w: %s: %w", ErrBadFile, s.objectKey, err)
	}
	if len(entries) != s.rowCount {
		return nil, fmt.Errorf("%w: %s: holds %d entries, recorded %d", ErrBadFile, s.objectKey, len(entries), s.rowCount)
	}
	for _, e := range entries {
		if e.TenantID != s.tenantID || e.TxID < s.txidFrom || e.TxID > s.txidTo {
			return nil, fmt.Errorf("%w: %s: holds an entry of another tenant or transaction range", ErrBadFile, s.objectKey)
		}
	}
	return entries, nil
}

// add files one entry under its row. It reports false for an entry already read.
func add(rows map[rowID]*row, e changelog.Entry) (bool, error) {
	id := rowID{e.Table, e.RowKey}
	data := e.Data
	if e.Op == "delete" {
		data = nil
	} else if len(data) == 0 {
		return false, fmt.Errorf("%w: %s %s version %d has no data", ErrBadFile, e.Table, e.RowKey, e.RowVersion)
	}
	if e.RowVersion < 1 {
		return false, fmt.Errorf("%w: %s %s has version %d", ErrBadFile, e.Table, e.RowKey, e.RowVersion)
	}
	digest := sha256.Sum256(append([]byte(e.Op+"\n"), data...))
	r := rows[id]
	if r == nil {
		r = &row{seen: map[int64][sha256.Size]byte{}}
		rows[id] = r
	}
	if old, ok := r.seen[e.RowVersion]; ok {
		if old != digest {
			return false, fmt.Errorf("%w: two different entries for %s %s version %d", ErrBadFile, e.Table, e.RowKey, e.RowVersion)
		}
		return false, nil
	}
	r.seen[e.RowVersion] = digest
	if e.RowVersion > r.last {
		r.last, r.data, r.schema = e.RowVersion, data, e.SchemaVersion
	}
	return true, nil
}

// checkComplete compares the archive with the source's version counters. Every version of every row must be in the
// archive unless it, and every later one, still waits to be shipped.
func checkComplete(rows map[rowID]*row, st state) error {
	for id, r := range rows {
		if r.last > st.versions[id] {
			return fmt.Errorf("%w: the archive has %s %s version %d, the source only %d; the source is not this archive's database",
				ErrBadFile, id.table, id.key, r.last, st.versions[id])
		}
	}
	for id, latest := range st.versions {
		var have map[int64][sha256.Size]byte
		var last int64
		if r := rows[id]; r != nil {
			have, last = r.seen, r.last
		}
		for v := int64(1); v <= latest; v++ {
			if _, ok := have[v]; ok {
				continue
			}
			if !st.unshipped[id][v] {
				return fmt.Errorf("%w: %s %s version %d is not in the archive", ErrGap, id.table, id.key, v)
			}
			if v < last {
				return fmt.Errorf("%w: %s %s version %d is not shipped yet but version %d is", ErrNotShipped, id.table, id.key, v, last)
			}
		}
	}
	return nil
}
