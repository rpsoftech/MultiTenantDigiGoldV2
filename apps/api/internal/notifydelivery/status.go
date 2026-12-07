package notifydelivery

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notify"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/notifydelivery/notifydeliverydb"
)

// ErrNoCallbacks is returned for a provider that does not report delivery status.
var ErrNoCallbacks = errors.New("notifydelivery: provider does not send delivery callbacks")

// Ingestor applies delivery reports from providers to the notification rows.
type Ingestor struct {
	DB       *db.Pool
	Registry *notify.Registry
	Log      *slog.Logger
	// Now is the clock for reports without a time. Nil means time.Now.
	Now func() time.Time
}

// Result counts what a callback did.
type Result struct {
	Applied int // rows whose status moved forward
	Ignored int // reports for unknown messages, or that would move a status backwards
}

// Apply checks and applies one callback of the named provider. Reports apply in order, so a repeated or late
// callback changes nothing: status never moves backwards.
func (i *Ingestor) Apply(ctx context.Context, provider string, header http.Header, body []byte) (Result, error) {
	p, err := i.Registry.Get(provider)
	if err != nil {
		return Result{}, err
	}
	rcv, ok := p.(notify.StatusReceiver)
	if !ok {
		return Result{}, ErrNoCallbacks
	}
	updates, err := rcv.ParseStatus(header, body)
	if err != nil {
		return Result{}, err
	}
	var res Result
	for _, u := range updates {
		applied, err := i.applyOne(ctx, p.Name(), u)
		if err != nil {
			return res, err
		}
		if applied {
			res.Applied++
		} else {
			res.Ignored++
		}
	}
	return res, nil
}

func (i *Ingestor) applyOne(ctx context.Context, provider string, u notify.StatusUpdate) (bool, error) {
	if u.ProviderMessageID == "" || !validStatus(u.Status) {
		return false, nil
	}
	at := u.At
	if at.IsZero() {
		at = time.Now()
		if i.Now != nil {
			at = i.Now()
		}
	}
	at = at.UTC()

	// The callback names no tenant: find the row through the narrow lookup policy, then update it inside a normal
	// tenant transaction.
	var found notifydeliverydb.FindNotificationByProviderMessageRow
	err := i.DB.WithTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := notifydeliverydb.New(tx)
		if err := q.SetNotifyLookup(ctx); err != nil {
			return err
		}
		var err error
		found, err = q.FindNotificationByProviderMessage(ctx, notifydeliverydb.FindNotificationByProviderMessageParams{
			Provider: provider, ProviderMessageID: &u.ProviderMessageID})
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		i.Log.InfoContext(ctx, "delivery report for an unknown message", "provider", provider)
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("notifydelivery: find message: %w", err)
	}
	var errText *string
	if u.Error != "" {
		t := short(errors.New(u.Error))
		errText = &t
	}
	var n int64
	err = i.DB.WithTenantTx(db.WithTenantID(ctx, found.TenantID), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		n, err = notifydeliverydb.New(tx).ApplyNotificationStatus(ctx, notifydeliverydb.ApplyNotificationStatusParams{
			Status: string(u.Status), At: at, Error: errText, TenantID: found.TenantID, Uuid: found.Uuid})
		return err
	})
	if err != nil {
		return false, fmt.Errorf("notifydelivery: apply status: %w", err)
	}
	return n > 0, nil
}

func validStatus(s notify.Status) bool {
	switch s {
	case notify.StatusSent, notify.StatusDelivered, notify.StatusRead, notify.StatusFailed:
		return true
	}
	return false
}

// Mount adds POST /webhooks/notifications/:provider to the app. It is not tenant scoped and not behind a login: the
// provider proves itself with the signature its ParseStatus checks.
func Mount(app *fiber.App, in *Ingestor) {
	app.Post("/webhooks/notifications/:provider", func(c fiber.Ctx) error {
		body := c.Body()
		if len(body) > 1<<20 {
			return httpx.Error(c, fiber.StatusRequestEntityTooLarge, "too_large", "callback too large")
		}
		header := http.Header{}
		for k, v := range c.Request().Header.All() {
			header.Add(string(k), string(v))
		}
		res, err := in.Apply(c.Context(), c.Params("provider"), header, body)
		switch {
		case errors.Is(err, notify.ErrBadSignature):
			return httpx.Error(c, fiber.StatusUnauthorized, "bad_signature", "callback signature is not valid")
		case errors.Is(err, notify.ErrBadCallback):
			return httpx.Error(c, fiber.StatusBadRequest, "bad_callback", "callback body cannot be read")
		case errors.Is(err, notify.ErrUnknownProvider), errors.Is(err, ErrNoCallbacks):
			return httpx.Error(c, fiber.StatusNotFound, "not_found", "no such provider")
		case err != nil:
			in.Log.ErrorContext(c.Context(), "delivery callback failed", "provider", c.Params("provider"), "error", err)
			return httpx.Error(c, fiber.StatusInternalServerError, "internal", "internal error")
		}
		return c.JSON(fiber.Map{"applied": res.Applied, "ignored": res.Ignored})
	})
}
