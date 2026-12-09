// Package events is the transactional outbox. A change and the event it causes are written in one transaction
// (Save). After the commit the event is published to a queue in Redis (Bus), a Consumer claims it atomically in the
// database and runs the handler, and a recovery job republishes events nobody processed.
//
// Delivery is at least once: a consumer can die after its side effect and before it marks the event processed.
// Handlers must therefore be idempotent. See docs/events.md for the event types and their payloads.
package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events/eventsdb"
)

// ErrSecretInPayload is returned by Save for a payload that names a secret. A payload points at things by id.
var ErrSecretInPayload = errors.New("events: payload must not carry secrets")

// Ref names one stored event on the queue. TenantID is the internal id and stays on the server.
type Ref struct {
	TenantID int64
	UUID     string
}

func (r Ref) String() string { return strconv.FormatInt(r.TenantID, 10) + ":" + r.UUID }

// ParseRef reads what Ref.String wrote.
func ParseRef(s string) (Ref, error) {
	t, u, ok := strings.Cut(s, ":")
	id, err := strconv.ParseInt(t, 10, 64)
	if !ok || err != nil || id <= 0 || u == "" {
		return Ref{}, fmt.Errorf("events: bad queue message %q", s)
	}
	return Ref{TenantID: id, UUID: u}, nil
}

// Event is a claimed event as a handler sees it.
type Event struct {
	UUID     string
	TenantID int64
	Type     string
	// Version is the version of the payload contract of this type. Events saved before versions existed are 1.
	Version   int
	Payload   json.RawMessage
	Attempts  int // including this try
	CreatedAt time.Time
}

// Save writes the event in the caller's transaction, so it commits or rolls back with the change that caused it.
// It does not publish: call Bus.Publish with the returned Ref after the commit.
// tx must be a tenant transaction (db.Pool.WithTenantTx) for the same tenant.
func Save(ctx context.Context, tx pgx.Tx, tenantID int64, eventType string, payload any) (Ref, error) {
	return SaveV(ctx, tx, tenantID, eventType, 1, payload)
}

// SaveV is Save for a payload contract that is not version 1. The version is part of the event envelope: a handler
// reads Event.Version and decides how to read the payload.
func SaveV(ctx context.Context, tx pgx.Tx, tenantID int64, eventType string, version int, payload any) (Ref, error) {
	if version < 1 || version > math.MaxInt32 {
		return Ref{}, fmt.Errorf("events: version must be between 1 and %d, got %d", math.MaxInt32, version)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return Ref{}, fmt.Errorf("events: payload: %w", err)
	}
	var obj map[string]any
	if err := json.Unmarshal(raw, &obj); err != nil || obj == nil {
		return Ref{}, errors.New("events: payload must be a JSON object")
	}
	if key, bad := secretKey(obj); bad {
		return Ref{}, fmt.Errorf("%w (field %q)", ErrSecretInPayload, key)
	}
	row, err := eventsdb.New(tx).InsertEvent(ctx, eventsdb.InsertEventParams{
		TenantID: tenantID, EventType: eventType, SchemaVersion: int32(version), Payload: raw,
	})
	if err != nil {
		return Ref{}, fmt.Errorf("events: save: %w", err)
	}
	return Ref{TenantID: tenantID, UUID: row.Uuid}, nil
}

// secretKey finds a field name that points at a secret, at any depth.
func secretKey(v any) (string, bool) {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if secretName(k) {
				return k, true
			}
			if name, bad := secretKey(child); bad {
				return name, true
			}
		}
	case []any:
		for _, child := range x {
			if name, bad := secretKey(child); bad {
				return name, true
			}
		}
	}
	return "", false
}

func secretName(k string) bool {
	k = strings.ToLower(k)
	switch k {
	case "code", "pin", "pan", "otp":
		return true
	}
	for _, part := range []string{"otp", "password", "passwd", "token", "secret", "aadhaar", "aadhar", "api_key", "apikey"} {
		if strings.Contains(k, part) {
			return true
		}
	}
	return false
}
