// Package audit appends rows to audit_logs inside the caller's transaction.
package audit

import (
	"context"
	"embed"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sqlq"
)

//go:embed queries/*.sql
var queryFS embed.FS

var queries = sqlq.Load(queryFS, "queries")

// Entry is one audit row. Never put secrets or one time codes in Detail.
type Entry struct {
	ActorType string // "staff" or "customer"
	ActorID   int64  // internal id, 0 for none
	Action    string
	Entity    string
	EntityID  int64 // internal id, 0 for none
	IP        string
	Detail    map[string]any
}

// Append writes the entry in tx. The transaction carries the tenant, so row-level security scopes it.
func Append(ctx context.Context, tx pgx.Tx, tenantID int64, now time.Time, e Entry) error {
	raw, err := json.Marshal(e.Detail)
	if err != nil {
		return fmt.Errorf("audit: detail: %w", err)
	}
	var actor, entity *int64
	if e.ActorID > 0 {
		actor = &e.ActorID
	}
	if e.EntityID > 0 {
		entity = &e.EntityID
	}
	if _, err := tx.Exec(ctx, queries.Q("InsertAuditLog"),
		tenantID, e.ActorType, actor, e.Action, e.Entity, entity, e.IP, raw, now); err != nil {
		return fmt.Errorf("audit: append: %w", err)
	}
	return nil
}
