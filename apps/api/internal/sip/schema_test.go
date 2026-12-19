package sip_test

import (
	"context"
	"github.com/jackc/pgx/v5"
	"testing"
	"time"

	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sip"
)

// The database refuses what the code must never produce.
func TestSchemaGuards(t *testing.T) {
	w := newWorld(t)
	c := w.customer(w.tn, "9876500001")
	s := w.create(c, "k", rupees1000, daily("10:00"))
	ctx := context.Background()
	var sipID int64
	if err := w.d.Admin.QueryRow(ctx, `SELECT id FROM sips WHERE uuid = $1::uuid`, s.UUID).Scan(&sipID); err != nil {
		t.Fatal(err)
	}
	at := ist(2026, 12, 7, 10, 0)
	insertRun := func(outcome string, amount int64, when time.Time) error {
		_, err := w.d.Admin.Exec(ctx, `INSERT INTO sip_runs (tenant_id, sip_id, scheduled_for, outcome, amount_paise) VALUES ($1, $2, $3, $4, $5)`,
			w.tn.ID, sipID, when, outcome, amount)
		return err
	}
	if err := insertRun("scheduled", rupees1000, at); err != nil {
		t.Fatal(err)
	}
	if err := insertRun("scheduled", rupees1000, at); err == nil {
		t.Error("two runs for one sip and time")
	}
	if err := insertRun("exploded", rupees1000, at.Add(24*time.Hour)); err == nil {
		t.Error("an unknown outcome was stored")
	}
	if err := insertRun("scheduled", 0, at.Add(48*time.Hour)); err == nil {
		t.Error("a run of zero paise was stored")
	}
	if err := insertRun("success", rupees1000, at.Add(72*time.Hour)); err == nil {
		t.Error("a successful run without a transaction was stored")
	}

	bad := map[string]string{
		"zero amount":         `UPDATE sips SET amount_paise = 0`,
		"four failures":       `UPDATE sips SET failure_count = 4`,
		"weekly without day":  `UPDATE sips SET frequency = 'weekly'`,
		"daily with a day":    `UPDATE sips SET day_of_week = 2`,
		"saturday":            `UPDATE sips SET frequency = 'weekly', day_of_week = 6`,
		"day 29":              `UPDATE sips SET frequency = 'monthly', day_of_month = 29`,
		"active without next": `UPDATE sips SET next_run_at = NULL`,
		"cancelled no reason": `UPDATE sips SET status = 'cancelled'`,
		"provider format":     `UPDATE sips SET payment_provider = 'Bad Name'`,
	}
	for name, q := range bad {
		if _, err := w.d.Admin.Exec(ctx, q); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// The scan permission opens the two tables to the scheduler only while the setting is on, and the application role
// without a tenant never sees a row otherwise.
func TestScanPolicy(t *testing.T) {
	w := newWorld(t)
	w.create(w.customer(w.tn, "9876500001"), "k", rupees1000, daily("10:00"))
	w.tick() // plans a run

	read := func(on bool) (sips, runs int) {
		t.Helper()
		err := w.d.App.WithTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
			if on {
				if _, err := tx.Exec(ctx, `SELECT set_config('app.sip_scan', 'on', true)`); err != nil {
					return err
				}
			}
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM sips`).Scan(&sips); err != nil {
				return err
			}
			return tx.QueryRow(ctx, `SELECT count(*) FROM sip_runs`).Scan(&runs)
		})
		if err != nil {
			t.Fatal(err)
		}
		return
	}
	if s, r := read(false); s != 0 || r != 0 {
		t.Fatalf("without the scan setting: %d sips, %d runs", s, r)
	}
	if s, r := read(true); s != 1 || r != 1 {
		t.Fatalf("with the scan setting: %d sips, %d runs", s, r)
	}
	// The setting dies with its transaction.
	if s, r := read(false); s != 0 || r != 0 {
		t.Fatalf("the scan setting leaked: %d sips, %d runs", s, r)
	}
	// The scan permission is read only.
	err := w.d.App.WithTx(context.Background(), func(ctx context.Context, tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT set_config('app.sip_scan', 'on', true)`); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE sips SET failure_count = 0`)
		if err == nil && tag.RowsAffected() != 0 {
			t.Errorf("the scan setting allowed %d rows to be changed", tag.RowsAffected())
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestTickNeedsNoTenantInContext(t *testing.T) {
	w := newWorld(t)
	w.create(w.customer(w.tn, "9876500001"), "k", rupees1000, daily("10:00"))
	// A context that already carries some other tenant must not confuse the scan: work is scoped per row's tenant.
	other := w.d.SeedTenant(t, "Other", "other.test", "active")
	w.at(ist(2026, 12, 7, 10, 5))
	if _, err := w.svc.Tick(db.WithTenantID(context.Background(), other.ID)); err != nil {
		t.Fatal(err)
	}
	if w.transactions() != 1 {
		t.Fatalf("%d transactions", w.transactions())
	}
	_ = sip.RunSuccess
}
