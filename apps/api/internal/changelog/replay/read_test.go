package replay

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog"
)

func TestAddSkipsRepeatsAndRejectsConflicts(t *testing.T) {
	rows := map[rowID]*row{}
	e := func(v int64, op, data string) changelog.Entry {
		return changelog.Entry{Table: "t", RowKey: "k", RowVersion: v, Op: op, Data: []byte(data)}
	}
	// Versions arrive out of order: the highest one wins.
	for _, in := range []changelog.Entry{e(2, "update", `{"a":2}`), e(1, "insert", `{"a":1}`)} {
		if added, err := add(rows, in); !added || err != nil {
			t.Fatal(added, err)
		}
	}
	if added, err := add(rows, e(2, "update", `{"a":2}`)); added || err != nil {
		t.Fatal("a repeated entry must be skipped", added, err)
	}
	if r := rows[rowID{"t", "k"}]; r.last != 2 || string(r.data) != `{"a":2}` {
		t.Fatalf("row = %d %s", r.last, r.data)
	}
	if _, err := add(rows, e(2, "update", `{"a":3}`)); !errors.Is(err, ErrBadFile) {
		t.Fatal(err)
	}
	for _, bad := range []changelog.Entry{e(0, "insert", `{}`), e(3, "update", ``)} {
		if _, err := add(rows, bad); !errors.Is(err, ErrBadFile) {
			t.Fatal(bad, err)
		}
	}
	if _, err := add(rows, e(3, "delete", ``)); err != nil || rows[rowID{"t", "k"}].data != nil {
		t.Fatal("a delete leaves no row", err)
	}
}

func TestCheckComplete(t *testing.T) {
	id := rowID{"t", "k"}
	rows := func(versions ...int64) map[rowID]*row {
		r := &row{seen: map[int64][sha256.Size]byte{}}
		for _, v := range versions {
			r.seen[v] = [sha256.Size]byte{}
			r.last = max(r.last, v)
		}
		return map[rowID]*row{id: r}
	}
	for name, tc := range map[string]struct {
		rows      map[rowID]*row
		latest    int64
		unshipped []int64
		want      error
	}{
		"complete":                    {rows(1, 2), 2, nil, nil},
		"tail not shipped":            {rows(1), 3, []int64{2, 3}, nil},
		"row not shipped":             {map[rowID]*row{}, 1, []int64{1}, nil},
		"middle missing":              {rows(1, 3), 3, nil, ErrGap},
		"tail missing":                {rows(1), 2, nil, ErrGap},
		"row missing":                 {map[rowID]*row{}, 1, nil, ErrGap},
		"older one waits to ship":     {rows(2), 2, []int64{1}, ErrNotShipped},
		"archive ahead of the source": {rows(1, 2), 1, nil, ErrBadFile},
	} {
		st := state{versions: map[rowID]int64{id: tc.latest}, unshipped: map[rowID]map[int64]bool{id: {}}}
		for _, v := range tc.unshipped {
			st.unshipped[id][v] = true
		}
		if err := checkComplete(tc.rows, st); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v, want %v", name, err, tc.want)
		}
	}
}

func TestInsertColumns(t *testing.T) {
	tb := table{columns: []column{{name: "id"}, {name: "total", generated: true}, {name: "added_later"}}}
	fields := func(data string) map[string]json.RawMessage {
		out := map[string]json.RawMessage{}
		if err := json.Unmarshal([]byte(data), &out); err != nil {
			t.Fatal(err)
		}
		return out
	}
	cols, err := insertColumns(tb, fields(`{"id":1,"total":2}`))
	if err != nil || !slices.Equal(cols, []string{`"id"`}) {
		t.Fatal(cols, err)
	}
	for _, bad := range []string{`{}`, `{"total":2}`, `{"id":1,"dropped_long_ago":2}`} {
		if cols, err := insertColumns(tb, fields(bad)); err == nil {
			t.Errorf("%s gave %v", bad, cols)
		}
	}
}
