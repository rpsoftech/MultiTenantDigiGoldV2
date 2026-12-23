package replay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

type column struct {
	name      string
	generated bool
	sequence  *string
}

type table struct {
	key     string
	dropped []string
	schema  int32
	columns []column
}

// load migrates the empty target and writes the final state of every row in one transaction.
func load(ctx context.Context, o Options, rows map[rowID]*row, res *Result) error {
	target, err := db.Connect(ctx, o.TargetURL, "")
	if err != nil {
		return fmt.Errorf("replay: connect target: %w", err)
	}
	defer target.Close()
	done, err := db.Migrate(ctx, target, o.Migrations)
	if err != nil {
		return fmt.Errorf("replay: migrate target: %w", err)
	}
	o.Log.InfoContext(ctx, "target migrated", "migrations", len(done))

	tx, err := target.Raw().Begin(ctx)
	if err != nil {
		return fmt.Errorf("replay: %w", err)
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// No triggers (the change log's and the append-only guards) and no foreign keys: rows arrive table by table.
	if _, err := tx.Exec(ctx, "SET LOCAL session_replication_role = replica"); err != nil {
		return fmt.Errorf("replay: %w", err)
	}
	tables, err := readTables(ctx, tx)
	if err != nil {
		return fmt.Errorf("replay: read target schema: %w", err)
	}

	ids := make([]rowID, 0, len(rows))
	for id := range rows {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool {
		if ids[i].table != ids[j].table {
			return ids[i].table < ids[j].table
		}
		return ids[i].key < ids[j].key
	})
	for _, id := range ids {
		t, ok := tables[id.table]
		if !ok {
			return fmt.Errorf("replay: table %q is not logged by these migrations", id.table)
		}
		r := rows[id]
		if r.schema > t.schema {
			return fmt.Errorf("replay: %s has schema version %d, this code knows %d: use a newer release", id.table, r.schema, t.schema)
		}
		present, err := apply(ctx, tx, id, t, r.data)
		if err != nil {
			return fmt.Errorf("replay: %s %s version %d: %w", id.table, id.key, r.last, err)
		}
		if present {
			res.Rows++
		}
	}
	if err := moveSequences(ctx, tx, tables); err != nil {
		return fmt.Errorf("replay: set sequences: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("replay: commit: %w", err)
	}
	return nil
}

// readTables describes every logged table of the target. Columns the log drops (hashes, sealed secrets) have no value
// to restore, so their NOT NULL and check constraints are removed from the scratch database.
func readTables(ctx context.Context, tx pgx.Tx) (map[string]table, error) {
	rows, err := tx.Query(ctx, queries.Q("TrackedTables"))
	if err != nil {
		return nil, err
	}
	out := map[string]table{}
	var name string
	var t table
	if _, err := pgx.ForEachRow(rows, []any{&name, &t.key, &t.dropped, &t.schema}, func() error {
		c := t
		c.dropped = slices.Clone(t.dropped)
		out[name] = c
		return nil
	}); err != nil {
		return nil, err
	}

	for name, t := range out {
		quoted := pgx.Identifier{"public", name}.Sanitize()
		rows, err := tx.Query(ctx, queries.Q("Columns"), quoted)
		if err != nil {
			return nil, err
		}
		var c column
		if _, err := pgx.ForEachRow(rows, []any{&c.name, &c.generated, &c.sequence}, func() error {
			t.columns = append(t.columns, c)
			return nil
		}); err != nil {
			return nil, err
		}
		out[name] = t

		if len(t.dropped) == 0 {
			continue
		}
		checks, err := tx.Query(ctx, queries.Q("ChecksOnColumns"), quoted, t.dropped)
		if err != nil {
			return nil, err
		}
		names, err := pgx.CollectRows(checks, pgx.RowTo[string])
		if err != nil {
			return nil, err
		}
		for _, check := range names {
			if _, err := tx.Exec(ctx, "ALTER TABLE "+quoted+" DROP CONSTRAINT "+pgx.Identifier{check}.Sanitize()); err != nil {
				return nil, err
			}
		}
		for _, col := range t.dropped {
			if _, err := tx.Exec(ctx, "ALTER TABLE "+quoted+" ALTER COLUMN "+pgx.Identifier{col}.Sanitize()+" DROP NOT NULL"); err != nil {
				return nil, err
			}
		}
	}
	return out, nil
}

// apply makes one row what its last entry says: gone, or exactly the logged values. It removes a row the migrations
// may have seeded under the same key first.
func apply(ctx context.Context, tx pgx.Tx, id rowID, t table, data json.RawMessage) (bool, error) {
	quoted := pgx.Identifier{"public", id.table}.Sanitize()
	if _, err := tx.Exec(ctx, "DELETE FROM "+quoted+" WHERE "+pgx.Identifier{t.key}.Sanitize()+"::text = $1", id.key); err != nil {
		return false, err
	}
	if data == nil {
		return false, nil
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return false, err
	}
	cols, err := insertColumns(t, fields)
	if err != nil {
		return false, err
	}
	list := strings.Join(cols, ", ")
	_, err = tx.Exec(ctx, "INSERT INTO "+quoted+" ("+list+") OVERRIDING SYSTEM VALUE SELECT "+list+
		" FROM jsonb_populate_record(NULL::"+quoted+", $1::text::jsonb)", string(data))
	if err != nil {
		return false, err
	}
	return true, nil
}

// insertColumns lists, quoted, the columns an entry fills. Only those it has: one added by a later migration keeps
// its default. A generated column is computed again.
func insertColumns(t table, fields map[string]json.RawMessage) ([]string, error) {
	var cols []string
	found := 0
	for _, c := range t.columns {
		if _, ok := fields[c.name]; !ok {
			continue
		}
		found++
		if !c.generated {
			cols = append(cols, pgx.Identifier{c.name}.Sanitize())
		}
	}
	if found != len(fields) {
		return nil, errors.New("the entry has a column the table no longer has")
	}
	if len(cols) == 0 {
		return nil, errors.New("the entry has no column to restore")
	}
	return cols, nil
}

// moveSequences sets the identity sequences past the restored ids.
func moveSequences(ctx context.Context, tx pgx.Tx, tables map[string]table) error {
	for name, t := range tables {
		for _, c := range t.columns {
			if c.sequence == nil {
				continue
			}
			col := pgx.Identifier{c.name}.Sanitize()
			_, err := tx.Exec(ctx, "SELECT setval($1::text::regclass, m) FROM (SELECT max("+col+") AS m FROM "+
				pgx.Identifier{"public", name}.Sanitize()+") s WHERE m IS NOT NULL", *c.sequence)
			if err != nil {
				return err
			}
		}
	}
	return nil
}
