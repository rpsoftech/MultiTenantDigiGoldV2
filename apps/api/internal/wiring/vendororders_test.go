package wiring_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/events"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/vendorbuy"
)

// The worker's order job must know who to tell and how to publish, and its consumer must handle the message.
func TestWorkerTellsOwnersAboutFailedVendorOrders(t *testing.T) {
	e := newEnv(t)
	tn := e.db.SeedTenant(t, "A", "a.test", "active")
	c := e.open(t)
	w, err := c.NewWorker()
	if err != nil {
		t.Fatal(err)
	}
	if w.VendorBuys.Owners == nil || w.VendorBuys.Bus == nil {
		t.Fatal("the order job cannot tell the owners")
	}
	var ref events.Ref
	err = c.Pool.WithTenantTx(db.WithTenantID(context.Background(), tn.ID), func(ctx context.Context, tx pgx.Tx) error {
		var err error
		// Nobody is an owner under this id, so the handler has nothing to send and is done.
		ref, err = events.Save(ctx, tx, tn.ID, vendorbuy.EventOrderFailed,
			map[string]any{"order_uuid": uuid.NewString(), "staff_uuid": uuid.NewString()})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Consumer.Process(context.Background(), ref); err != nil {
		t.Fatal(err)
	}
	if !eventState(t, e, ref.UUID) {
		t.Fatal("the event was not handled")
	}
}
