package replay_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/replay"
)

func export(t *testing.T, s *source, tenantUUID string) (replay.ExportResult, []changelog.Entry, error) {
	t.Helper()
	var out bytes.Buffer
	res, err := replay.Export(context.Background(), replay.ExportOptions{SourceURL: s.db.URL, Store: s.store,
		Keys: s.shipper.Keys, TenantUUID: tenantUUID, Out: &out})
	var entries []changelog.Entry
	for dec := json.NewDecoder(&out); dec.More(); {
		var e changelog.Entry
		if err := dec.Decode(&e); err != nil {
			t.Fatal(err)
		}
		entries = append(entries, e)
	}
	return res, entries, err
}

func TestExportHoldsOneTenantsWholeHistory(t *testing.T) {
	s := newSource(t)
	seed(t, s.db)
	s.ship(t)
	// Written after the last shipping run: only the database has it.
	exec(t, s.db, `UPDATE customers SET first_name = 'Other' WHERE phone = '9000000002'`)
	exec(t, s.db, `UPDATE customers SET first_name = 'Later' WHERE phone = '9000000001'`)

	var a string
	var id int64
	row := s.db.Admin.QueryRow(context.Background(), `SELECT id, uuid::text FROM tenants WHERE name = 'Shop A'`)
	if err := row.Scan(&id, &a); err != nil {
		t.Fatal(err)
	}
	res, entries, err := export(t, s, a)
	if err != nil {
		t.Fatal(err)
	}
	want := queryInt(t, s.db, `SELECT count(*) FROM changelog.entries WHERE tenant_id = $1`, id)
	if int64(len(entries)) != want || res.Entries != len(entries) || res.Unshipped != 1 || res.Files == 0 {
		t.Fatalf("result %+v, %d lines, the database has %d", res, len(entries), want)
	}
	seen := map[int64]bool{}
	for _, e := range entries {
		if e.TenantID != id || seen[e.ID] || strings.Contains(string(e.Data), "9000000002") {
			t.Fatalf("wrong or repeated entry %+v", e)
		}
		seen[e.ID] = true
	}
	if last := entries[len(entries)-1]; !strings.Contains(string(last.Data), "Later") {
		t.Fatalf("last entry = %s", last.Data)
	}

	// The hot copy goes, the export stays whole.
	exec(t, s.db, `DELETE FROM changelog.entries e USING changelog.watermark w WHERE e.txid <= w.txid`)
	if _, again, err := export(t, s, a); err != nil || len(again) != len(entries) {
		t.Fatal(len(again), err)
	}
}

func TestExportRefusesWhatItCannotRead(t *testing.T) {
	s := newSource(t)
	seed(t, s.db)
	s.ship(t)
	for _, u := range []string{"", "nope", "00000000-0000-0000-0000-000000000000"} {
		if _, entries, err := export(t, s, u); !errors.Is(err, replay.ErrNoTenant) || len(entries) != 0 {
			t.Errorf("uuid %q: %d entries, %v", u, len(entries), err)
		}
	}
	var a string
	if err := s.db.Admin.QueryRow(context.Background(), `SELECT uuid::text FROM tenants WHERE name = 'Shop A'`).Scan(&a); err != nil {
		t.Fatal(err)
	}
	keys, err := s.store.List(context.Background(), "changelog/"+a+"/")
	if err != nil || len(keys) == 0 {
		t.Fatal(keys, err)
	}
	if err := s.store.Delete(context.Background(), keys[len(keys)-1]); err != nil {
		t.Fatal(err)
	}
	if _, _, err := export(t, s, a); !errors.Is(err, replay.ErrMissingFile) {
		t.Fatal(err)
	}
}
