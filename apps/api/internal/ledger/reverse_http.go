package ledger

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// MaxReasonLen is the longest reason of a reversal, in characters.
const MaxReasonLen = 500

type reversalJSON struct {
	TransactionUUID string `json:"transaction_uuid"`
	EntryUUID       string `json:"entry_uuid"`
	Metal           string `json:"metal"`
	QuantityMg      int64  `json:"quantity_mg"`
	BalanceMg       int64  `json:"balance_mg"`
}

// reverseHandler serves POST /admin/transactions/:uuid/reverse. The reversal and its audit row are written in one
// transaction. A request made under impersonation is allowed, and the audit row names the platform user too.
func reverseHandler(pool *db.Pool, now func() time.Time, log *slog.Logger) fiber.Handler {
	return func(c fiber.Ctx) error {
		key, ok := txhttp.IdempotencyKey(c)
		if !ok {
			return txhttp.MissingKey(c)
		}
		var in struct {
			Reason string `json:"reason"`
		}
		if len(c.Body()) > 0 && c.Bind().JSON(&in) != nil {
			return txhttp.BadBody(c)
		}
		reason := strings.TrimSpace(in.Reason)
		if reason == "" || utf8.RuneCountInString(reason) > MaxReasonLen {
			return httpx.Error(c, fiber.StatusBadRequest, "reason_required", "give a reason of 1 to 500 characters")
		}
		p, _ := auth.PrincipalFrom(c.Context())
		var out ReversedTransaction
		err := pool.WithTenantTx(c.Context(), func(ctx context.Context, tx pgx.Tx) error {
			at := now()
			var err error
			if out, err = ReverseTransaction(ctx, tx, c.Params("uuid"), key, at); err != nil || out.Replayed {
				return err
			}
			tenantID, _ := db.TenantID(ctx)
			return audit.Append(ctx, tx, tenantID, at, audit.Entry{
				ActorType: "staff", ActorID: p.StaffID, Action: "ledger.reversed", Entity: "transaction",
				EntityID: out.TransactionID, IP: c.IP(),
				Detail: map[string]any{"reason": reason, "transaction": out.TransactionUUID, "entry": out.EntryUUID, "quantity_mg": out.QuantityMg},
			})
		})
		switch {
		case errors.Is(err, ErrEntryNotFound):
			return txhttp.NotFound(c)
		case errors.Is(err, ErrAlreadyReversed):
			return httpx.Error(c, fiber.StatusConflict, "already_reversed", "this transaction was already reversed")
		case errors.Is(err, ErrKeyConflict):
			return httpx.Error(c, fiber.StatusConflict, "idempotency_key_reused", "this Idempotency-Key was used for a different request")
		case errors.Is(err, ErrNotReversible):
			return httpx.Error(c, fiber.StatusUnprocessableEntity, "not_reversible", "only a purchase or counter credit can be reversed")
		case errors.Is(err, ErrInsufficientBalance):
			return httpx.Error(c, fiber.StatusUnprocessableEntity, "insufficient_balance", "the customer no longer holds this much metal")
		case err != nil:
			return txhttp.Internal(c, log, err)
		}
		status := fiber.StatusCreated
		if out.Replayed {
			status = fiber.StatusOK
		}
		return c.Status(status).JSON(reversalJSON{
			TransactionUUID: out.TransactionUUID, EntryUUID: out.EntryUUID, Metal: out.Metal,
			QuantityMg: out.QuantityMg, BalanceMg: out.BalanceMg,
		})
	}
}
