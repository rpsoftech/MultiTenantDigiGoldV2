package backup

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
)

// DefaultMaxExportRows caps one table of one export, so a runaway table fails the export (code too_large) instead
// of the worker's memory. The zip is built in memory; very large tenants need the streaming store (see the PR notes).
const DefaultMaxExportRows = 2_000_000

// ErrTooLarge is returned when a table holds more rows than the cap.
var ErrTooLarge = errors.New("backup: export table too large")

// Manifest is manifest.json, the first file of every export.
type Manifest struct {
	Format      int            `json:"format"`
	TenantUUID  string         `json:"tenant_uuid"`
	GeneratedAt time.Time      `json:"generated_at"`
	Tables      map[string]int `json:"tables"`
	// Notes tell the reader what was left out and how sensitive data was treated.
	Notes []string `json:"notes"`
}

// BuiltExport is a finished zip with what it holds.
type BuiltExport struct {
	Zip   []byte
	Rows  map[string]int
	Files int
}

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

// Build reads the allow-listed tables of the tenant in ctx and returns the zip: manifest.json and one
// tables/<name>.json file per table, each a JSON array of rows ordered by id. Everything is read in one tenant
// transaction, so row-level security limits every query to that tenant, and an unscoped context fails closed.
//
// Internal numeric ids never leave the server: the row's own "id" and every "<x>_id" number are removed, and a column
// that is a foreign key to an exported table with a uuid is replaced by "<x>_uuid", so rows still join by public id.
// A numeric id that cannot be turned into a uuid (it points at a table that is not exported, or at nothing) is dropped.
//
// The table names come from ExportTables, never from a caller. The SQL is built from them with quoteIdent because
// sqlc cannot express a table name as a parameter; each statement still runs on the tenant transaction.
func (s *Service) Build(ctx context.Context, tenantUUID string) (BuiltExport, error) {
	if _, ok := db.TenantID(ctx); !ok {
		return BuiltExport{}, db.ErrNoTenant
	}
	maxRows := s.MaxExportRows
	if maxRows <= 0 {
		maxRows = DefaultMaxExportRows
	}
	now := s.now()
	data := make([][]map[string]json.RawMessage, len(ExportTables))
	var fks map[string]map[string]string
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if fks, err = foreignKeys(ctx, tx); err != nil {
			return err
		}
		for i, t := range ExportTables {
			if data[i], err = s.readTable(ctx, tx, t, maxRows); err != nil {
				return fmt.Errorf("table %s: %w", t.Name, err)
			}
		}
		return nil
	})
	if err != nil {
		return BuiltExport{}, err
	}
	uuids := map[string]map[int64]string{} // table -> internal id -> public uuid
	for i, t := range ExportTables {
		m := map[int64]string{}
		for _, row := range data[i] {
			var id int64
			var u string
			if json.Unmarshal(row["id"], &id) == nil && json.Unmarshal(row["uuid"], &u) == nil {
				m[id] = u
			}
		}
		uuids[t.Name] = m
	}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	rows := map[string]int{}
	for i, t := range ExportTables {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: "tables/" + t.Name + ".json", Method: zip.Deflate, Modified: now})
		if err != nil {
			return BuiltExport{}, err
		}
		var out bytes.Buffer
		out.WriteByte('[')
		for n, row := range data[i] {
			clean, err := json.Marshal(publicRow(row, fks[t.Name], uuids))
			if err != nil {
				return BuiltExport{}, err
			}
			if n > 0 {
				out.WriteByte(',')
			}
			out.WriteByte('\n')
			out.Write(clean)
		}
		out.WriteString("\n]\n")
		if _, err := w.Write(out.Bytes()); err != nil {
			return BuiltExport{}, err
		}
		rows[t.Name] = len(data[i])
		data[i] = nil
	}
	man, err := json.MarshalIndent(Manifest{Format: 1, TenantUUID: tenantUUID, GeneratedAt: now, Tables: rows, Notes: []string{
		"One file per table. Rows refer to each other by public uuid (customer_uuid and so on); internal numeric ids are not exported.",
		"Money is in paise and metal in milligrams, as integers. Times are UTC.",
		"KYC data is masked: the platform never stores a full PAN or Aadhaar number.",
		"Credentials, login sessions, one time code hashes and provider secrets are not exported.",
	}}, "", "  ")
	if err != nil {
		return BuiltExport{}, err
	}
	mw, err := zw.CreateHeader(&zip.FileHeader{Name: "manifest.json", Method: zip.Deflate, Modified: now})
	if err != nil {
		return BuiltExport{}, err
	}
	if _, err := mw.Write(man); err != nil {
		return BuiltExport{}, err
	}
	if err := zw.Close(); err != nil {
		return BuiltExport{}, err
	}
	return BuiltExport{Zip: buf.Bytes(), Rows: rows, Files: len(ExportTables) + 1}, nil
}

// foreignKeys maps table -> column -> referenced table for the single column foreign keys of the exported tables.
// Hand-written: it reads the catalog, which sqlc has no schema for.
func foreignKeys(ctx context.Context, tx pgx.Tx) (map[string]map[string]string, error) {
	names := make([]string, len(ExportTables))
	for i, t := range ExportTables {
		names[i] = t.Name
	}
	r, err := tx.Query(ctx, `SELECT c.conrelid::regclass::text, a.attname, c.confrelid::regclass::text
		FROM pg_constraint c JOIN pg_attribute a ON a.attrelid = c.conrelid AND a.attnum = c.conkey[1]
		WHERE c.contype = 'f' AND cardinality(c.conkey) = 1 AND c.conrelid::regclass::text = ANY($1)`, names)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	out := map[string]map[string]string{}
	for r.Next() {
		var table, col, ref string
		if err := r.Scan(&table, &col, &ref); err != nil {
			return nil, err
		}
		if out[table] == nil {
			out[table] = map[string]string{}
		}
		out[table][col] = ref
	}
	return out, r.Err()
}

// readTable reads the rows of one table with the credential columns already removed.
func (s *Service) readTable(ctx context.Context, tx pgx.Tx, t ExportTable, maxRows int) ([]map[string]json.RawMessage, error) {
	// Hand-written on purpose: the table name is a value from the fixed allow-list, which sqlc cannot take as a parameter.
	r, err := tx.Query(ctx, "SELECT to_jsonb(t) FROM "+quoteIdent(t.Name)+" t ORDER BY t.id")
	if err != nil {
		return nil, err
	}
	defer r.Close()
	var out []map[string]json.RawMessage
	for r.Next() {
		var raw []byte
		if err := r.Scan(&raw); err != nil {
			return nil, err
		}
		if len(out) >= maxRows {
			return nil, ErrTooLarge
		}
		var m map[string]json.RawMessage
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		for k := range m {
			if sensitiveColumn.MatchString(k) {
				delete(m, k)
			}
		}
		for _, k := range t.Deny {
			delete(m, k)
		}
		out = append(out, m)
	}
	return out, r.Err()
}

// publicRow removes internal ids from a row and turns foreign keys into uuids (see Build).
func publicRow(row map[string]json.RawMessage, fk map[string]string, uuids map[string]map[int64]string) map[string]json.RawMessage {
	out := make(map[string]json.RawMessage, len(row))
	for k, v := range row {
		if k == "id" {
			continue
		}
		var id int64
		// null decodes into an int64 without an error, so it is told apart first: a null reference is no reference.
		isNum := !bytes.Equal(bytes.TrimSpace(v), []byte("null")) && json.Unmarshal(v, &id) == nil
		if ref, ok := fk[k]; ok {
			if isNum {
				if u, found := uuids[ref][id]; found {
					// uuids hold values read from a jsonb text column, so a quoted string is what they were.
					out[strings.TrimSuffix(k, "_id")+"_uuid"] = json.RawMessage(strconv.Quote(u))
				}
			}
			continue // null, or a reference that cannot be named publicly
		}
		if isNum && strings.HasSuffix(k, "_id") {
			continue // an internal id of something else (a polymorphic reference, a counter)
		}
		out[k] = v
	}
	return out
}
