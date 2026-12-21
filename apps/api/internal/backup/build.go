package backup

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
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
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	rows := map[string]int{}
	add := func(name string) (*bytes.Buffer, func() error, error) {
		w, err := zw.CreateHeader(&zip.FileHeader{Name: name, Method: zip.Deflate, Modified: now})
		if err != nil {
			return nil, nil, err
		}
		b := &bytes.Buffer{}
		return b, func() error { _, err := w.Write(b.Bytes()); return err }, nil
	}
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		for _, t := range ExportTables {
			b, flush, err := add("tables/" + t.Name + ".json")
			if err != nil {
				return err
			}
			n, err := s.dumpTable(ctx, tx, t, b, maxRows)
			if err != nil {
				return fmt.Errorf("table %s: %w", t.Name, err)
			}
			if err := flush(); err != nil {
				return err
			}
			rows[t.Name] = n
		}
		return nil
	})
	if err != nil {
		return BuiltExport{}, err
	}
	man, err := json.MarshalIndent(Manifest{Format: 1, TenantUUID: tenantUUID, GeneratedAt: now, Tables: rows, Notes: []string{
		"One file per table, rows ordered by internal id. Public ids are the uuid columns.",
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

// dumpTable writes the rows of one table as a JSON array and returns how many it wrote.
func (s *Service) dumpTable(ctx context.Context, tx pgx.Tx, t ExportTable, out *bytes.Buffer, maxRows int) (int, error) {
	// Hand-written on purpose: the table name is a value from the fixed allow-list, which sqlc cannot take as a parameter.
	q := "SELECT to_jsonb(t) FROM " + quoteIdent(t.Name) + " t ORDER BY t.id"
	r, err := tx.Query(ctx, q)
	if err != nil {
		return 0, err
	}
	defer r.Close()
	out.WriteByte('[')
	n := 0
	for r.Next() {
		var raw []byte
		if err := r.Scan(&raw); err != nil {
			return 0, err
		}
		if n >= maxRows {
			return 0, ErrTooLarge
		}
		clean, err := scrub(raw, t.Deny)
		if err != nil {
			return 0, err
		}
		if n > 0 {
			out.WriteByte(',')
		}
		out.WriteByte('\n')
		out.Write(clean)
		n++
	}
	if err := r.Err(); err != nil {
		return 0, err
	}
	out.WriteString("\n]\n")
	return n, nil
}

// scrub drops denied and credential-looking columns from one row. Keys are written sorted, so equal data gives
// equal bytes.
func scrub(raw []byte, deny []string) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	for k := range m {
		if sensitiveColumn.MatchString(k) {
			delete(m, k)
		}
	}
	for _, k := range deny {
		delete(m, k)
	}
	return json.Marshal(m)
}
