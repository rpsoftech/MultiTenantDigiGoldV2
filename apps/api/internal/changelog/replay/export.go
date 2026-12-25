package replay

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/changelog/archive"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/secretbox"
)

// ExportOptions says whose history to export and where from.
type ExportOptions struct {
	// SourceURL is the database that lists the archive files, with the login that owns the change log.
	SourceURL  string
	Store      archive.Store
	Keys       *secretbox.Keyring
	TenantUUID string
	Out        io.Writer
}

// ExportResult says what was written. Unshipped entries are counted in Entries too.
type ExportResult struct {
	Files, Entries, Unshipped int
}

// ErrNoTenant is returned for a uuid that no tenant has.
var ErrNoTenant = errors.New("replay: no such tenant")

// Export writes one tenant's whole change history to Out as JSON lines, one entry per line: first what the archive
// holds, then what is still waiting to be shipped. Months already dropped from the database come from the archive.
// Every file is checked as for a replay. Nothing of another tenant is read, and nothing is changed. The entries are
// as the log keeps them, internal ids included, so the file is for the operator to hand over with care.
func Export(ctx context.Context, o ExportOptions) (ExportResult, error) {
	var res ExportResult
	if o.Store == nil || o.Keys == nil || o.Out == nil {
		return res, errors.New("replay: export needs an archive store, master keys and somewhere to write")
	}
	id, err := uuid.Parse(o.TenantUUID)
	if err != nil {
		return res, fmt.Errorf("%w: %q is not a uuid", ErrNoTenant, o.TenantUUID)
	}
	source, err := connectSource(ctx, o.SourceURL)
	if err != nil {
		return res, err
	}
	defer source.Close()

	// One snapshot, so an entry is either listed in a file or still unshipped, never both or neither.
	tx, err := source.Raw().BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return res, fmt.Errorf("replay: read source: %w", err)
	}
	tenantID, shipments, unshipped, err := readTenant(ctx, tx, id.String())
	_ = tx.Rollback(context.WithoutCancel(ctx))
	if err != nil {
		return res, fmt.Errorf("replay: read source: %w", err)
	}

	enc := json.NewEncoder(o.Out)
	if len(shipments) > 0 {
		key, err := (&changelog.Shipper{DB: source, Keys: o.Keys}).TenantKey(ctx, tenantID)
		if err != nil {
			return res, fmt.Errorf("replay: %w", err)
		}
		for _, s := range shipments {
			entries, err := openShipment(ctx, o.Store, key, s)
			if err != nil {
				return res, err
			}
			for _, e := range entries {
				if err := enc.Encode(e); err != nil {
					return res, fmt.Errorf("replay: write export: %w", err)
				}
			}
			res.Files++
			res.Entries += len(entries)
		}
	}
	for _, e := range unshipped {
		if err := enc.Encode(e); err != nil {
			return res, fmt.Errorf("replay: write export: %w", err)
		}
	}
	res.Entries += len(unshipped)
	res.Unshipped = len(unshipped)
	return res, nil
}

// readTenant reads the tenant's unshipped entries and file list. The entries come first: that locks the log, so no
// month can be dropped until the snapshot ends.
func readTenant(ctx context.Context, tx pgx.Tx, tenantUUID string) (int64, []shipment, []changelog.Entry, error) {
	var filtered bool
	if err := tx.QueryRow(ctx, queries.Q("RLSActive")).Scan(&filtered); err != nil {
		return 0, nil, nil, err
	}
	if filtered {
		return 0, nil, nil, errors.New("row-level security hides the change log from the source role; connect as its owner")
	}
	var id *int64
	if err := tx.QueryRow(ctx, queries.Q("TenantID"), tenantUUID).Scan(&id); err != nil {
		return 0, nil, nil, err
	}
	if id == nil {
		return 0, nil, nil, fmt.Errorf("%w: %s", ErrNoTenant, tenantUUID)
	}

	rows, err := tx.Query(ctx, queries.Q("TenantUnshipped"), *id)
	if err != nil {
		return 0, nil, nil, err
	}
	var unshipped []changelog.Entry
	var e changelog.Entry
	var data []byte
	if _, err := pgx.ForEachRow(rows, []any{&e.ID, &e.TenantID, &e.Table, &e.RowKey, &e.Op, &e.RowVersion, &data,
		&e.ActorKind, &e.ActorRef, &e.RequestID, &e.TxID, &e.SchemaVersion, &e.CreatedAt}, func() error {
		e.Data, e.CreatedAt = append(json.RawMessage(nil), data...), e.CreatedAt.UTC()
		unshipped = append(unshipped, e)
		return nil
	}); err != nil {
		return 0, nil, nil, err
	}

	if rows, err = tx.Query(ctx, queries.Q("TenantShipments"), *id); err != nil {
		return 0, nil, nil, err
	}
	var shipments []shipment
	var s shipment
	_, err = pgx.ForEachRow(rows, []any{&s.tenantID, &s.objectKey, &s.rowCount, &s.size, &s.sha256, &s.txidFrom, &s.txidTo},
		func() error { shipments = append(shipments, s); return nil })
	return *id, shipments, unshipped, err
}
