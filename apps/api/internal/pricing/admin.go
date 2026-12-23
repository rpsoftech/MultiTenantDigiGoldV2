package pricing

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/pricing/pricingdb"
)

// ErrSettingsChanged means the settings are not the ones the change was made from.
var ErrSettingsChanged = errors.New("pricing: the settings have changed")

// Editable is the part of one metal's settings the shop owner sets.
type Editable struct {
	Mode            Mode       `json:"mode"`
	FixedRatePaiseG int64      `json:"fixed_rate_paise_g"` // 0 in dynamic mode
	MarginType      MarginType `json:"margin_type"`
	MarginValue     int64      `json:"margin_value"` // paise per gram, or basis points; 0 with no margin
	GSTEnabled      bool       `json:"gst_enabled"`
	GSTBps          int64      `json:"gst_bps"`
	WeekendTrading  bool       `json:"weekend_trading"`
}

// check refuses settings the engine could not price with, and values that would be stored but never used.
func (e Editable) check(m Metal) error {
	bad := func(msg string) error { return fmt.Errorf("%w: %s", ErrBadSettings, msg) }
	switch {
	case e.Mode == Dynamic && e.FixedRatePaiseG != 0:
		return bad("a dynamic price takes no fixed rate")
	case e.MarginType == MarginNone && e.MarginValue != 0:
		return bad("no margin takes no margin value")
	case e.Mode == Fixed && e.MarginType != MarginNone:
		return bad("a fixed price takes no margin")
	}
	return Settings{Metal: m, Mode: e.Mode, FixedRatePaiseG: e.FixedRatePaiseG, MarginType: e.MarginType,
		MarginValue: e.MarginValue, GSTEnabled: e.GSTEnabled, GSTBps: e.GSTBps}.Validate()
}

// Saved is one metal's stored settings. UpdatedAt is what the next change must be made from.
type Saved struct {
	Metal Metal
	Editable
	UpdatedAt time.Time
}

// Actor is the staff member making a change.
type Actor struct {
	StaffID int64
	IP      string
}

// Admin reads and writes the pricing settings of the tenant in the context.
type Admin struct {
	Pool *db.Pool
	Now  func() time.Time // times the audit row; nil means time.Now
}

type savedRow struct {
	id int64
	Saved
}

func listRows(ctx context.Context, q *pricingdb.Queries, tenantID int64) ([]savedRow, error) {
	rows, err := q.ListPricingSettingsAdmin(ctx, tenantID)
	if err != nil {
		return nil, fmt.Errorf("pricing: list settings: %w", err)
	}
	out := make([]savedRow, 0, len(rows))
	for _, r := range rows {
		out = append(out, savedRow{id: r.ID, Saved: Saved{Metal: Metal(r.Metal), UpdatedAt: r.UpdatedAt, Editable: Editable{
			Mode: Mode(r.PriceMode), FixedRatePaiseG: r.FixedRatePaiseG, MarginType: MarginType(r.MarginType),
			MarginValue: r.MarginValue, GSTEnabled: r.GstEnabled, GSTBps: int64(r.GstBps), WeekendTrading: r.WeekendTrading}}})
	}
	return out, nil
}

// List returns the metals that have settings.
func (a *Admin) List(ctx context.Context) ([]Saved, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	var out []Saved
	err := a.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := listRows(ctx, pricingdb.New(tx), tenantID)
		for _, r := range rows {
			out = append(out, r.Saved)
		}
		return err
	})
	return out, err
}

// Save stores one metal's settings and audits the change. base is UpdatedAt of the settings the change was made
// from, nil when the metal had none: anything else is ErrSettingsChanged, so two editors never overwrite each
// other. Saving what is already stored changes nothing, so a retried save succeeds.
func (a *Admin) Save(ctx context.Context, who Actor, m Metal, base *time.Time, e Editable) (Saved, error) {
	if !m.Valid() {
		return Saved{}, ErrBadMetal
	}
	if err := e.check(m); err != nil {
		return Saved{}, err
	}
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Saved{}, db.ErrNoTenant
	}
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	var out Saved
	err := a.Pool.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := pricingdb.New(tx)
		if err := q.LockPricingSettings(ctx, pricingdb.LockPricingSettingsParams{TenantID: tenantID, Metal: string(m)}); err != nil {
			return fmt.Errorf("pricing: lock settings: %w", err)
		}
		rows, err := listRows(ctx, q, tenantID)
		if err != nil {
			return err
		}
		var old *savedRow
		for i := range rows {
			if rows[i].Metal == m {
				old = &rows[i]
			}
		}
		if old != nil && old.Editable == e {
			out = old.Saved
			return nil
		}
		if (old == nil) != (base == nil) || (old != nil && !old.UpdatedAt.Equal(*base)) {
			return ErrSettingsChanged
		}
		res, err := q.UpsertPricingSettings(ctx, pricingdb.UpsertPricingSettingsParams{TenantID: tenantID,
			Metal: pricingdb.MetalT(m), PriceMode: pricingdb.PriceModeT(e.Mode), FixedRatePaiseG: e.FixedRatePaiseG,
			MarginType: pricingdb.MarginTypeT(e.MarginType), MarginValue: e.MarginValue, GstEnabled: e.GSTEnabled,
			GstBps: int32(e.GSTBps), WeekendTrading: e.WeekendTrading})
		if err != nil {
			return fmt.Errorf("pricing: save settings: %w", err)
		}
		out = Saved{Metal: m, Editable: e, UpdatedAt: res.UpdatedAt}
		detail := map[string]any{"metal": m, "after": e}
		if old != nil {
			detail["before"] = old.Editable
		}
		return audit.Append(ctx, tx, tenantID, now(), audit.Entry{ActorType: "staff", ActorID: who.StaffID,
			Action: "pricing_settings.save", Entity: "pricing_settings", EntityID: res.ID, IP: who.IP, Detail: detail})
	})
	if err != nil {
		return Saved{}, err
	}
	return out, nil
}
