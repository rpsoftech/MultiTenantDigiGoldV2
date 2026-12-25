package auth

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth/authdb"
)

// ErrBadCursor means a page cursor was not one the platform audit list gave out.
var ErrBadCursor = errors.New("auth: unknown page cursor")

// TrailEntry is one row of the platform audit list. It holds no internal id but TenantID, which stays on the server.
type TrailEntry struct {
	At       time.Time
	Action   string
	TenantID int64 // 0 for an event of the platform itself
	// Actor is the platform user who acted, empty for the command line of the server. Account is the platform account
	// the action was about.
	Actor, Account string
	Detail         map[string]any
}

// trailDetail are the details the list shows. Every module writes its own, so anything not named here stays out.
var trailDetail = []string{"session", "reason", "method", "path", "expires_at", "email", "role", "active"}

// PlatformTrail returns up to limit entries, newest first, after the page that gave cursor, and the cursor of the
// next page when there is one.
func (s *Service) PlatformTrail(ctx context.Context, cursor string, limit int) ([]TrailEntry, string, error) {
	before, err := s.openCursor(cursor)
	if err != nil {
		return nil, "", err
	}
	out, next := []TrailEntry{}, ""
	err = s.platformTx(ctx, func(ctx context.Context, tx pgx.Tx, q *authdb.Queries) error {
		rows, err := q.ListPlatformTrail(ctx, authdb.ListPlatformTrailParams{BeforeID: before, MaxRows: int32(limit) + 1})
		if err != nil {
			return fmt.Errorf("auth: platform audit: %w", err)
		}
		if len(rows) > limit {
			rows = rows[:limit]
			if next, err = s.sealCursor(rows[limit-1].ID); err != nil {
				return err
			}
		}
		for _, r := range rows {
			e := TrailEntry{At: r.CreatedAt.UTC(), Action: r.Action}
			if r.TenantID != nil {
				e.TenantID = *r.TenantID
			}
			if r.ActorEmail != nil {
				e.Actor = *r.ActorEmail
			}
			if r.AccountEmail != nil {
				e.Account = *r.AccountEmail
			}
			var all map[string]any
			if len(r.Detail) > 0 {
				if err := json.Unmarshal(r.Detail, &all); err != nil {
					return fmt.Errorf("auth: audit detail: %w", err)
				}
			}
			for _, k := range trailDetail {
				if v, ok := all[k]; ok {
					if e.Detail == nil {
						e.Detail = map[string]any{}
					}
					e.Detail[k] = v
				}
			}
			out = append(out, e)
		}
		return nil
	})
	if err != nil {
		return nil, "", err
	}
	return out, next, nil
}

// The cursor is the internal id of the last row shown, encrypted: callers can neither read nor make one.
func (s *Service) cursorCipher() (cipher.AEAD, error) {
	h := hmac.New(sha256.New, s.cfg.Secret)
	h.Write([]byte("platform-audit-cursor"))
	block, err := aes.NewCipher(h.Sum(nil))
	if err != nil {
		return nil, fmt.Errorf("auth: cursor: %w", err)
	}
	return cipher.NewGCM(block)
}

func (s *Service) sealCursor(id int64) (string, error) {
	gcm, err := s.cursorCipher()
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", fmt.Errorf("auth: cursor: %w", err)
	}
	return base64.RawURLEncoding.EncodeToString(gcm.Seal(nonce, nonce, binary.BigEndian.AppendUint64(nil, uint64(id)), nil)), nil
}

// openCursor returns 0 for no cursor.
func (s *Service) openCursor(cursor string) (int64, error) {
	if cursor == "" {
		return 0, nil
	}
	gcm, err := s.cursorCipher()
	if err != nil {
		return 0, err
	}
	raw, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil || len(raw) < gcm.NonceSize() {
		return 0, ErrBadCursor
	}
	plain, err := gcm.Open(nil, raw[:gcm.NonceSize()], raw[gcm.NonceSize():], nil)
	if err != nil || len(plain) != 8 {
		return 0, ErrBadCursor
	}
	return int64(binary.BigEndian.Uint64(plain)), nil
}
