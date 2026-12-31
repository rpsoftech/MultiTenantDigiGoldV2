package ledger

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/ledger/reportdb"
)

// Export limits: the range is in IST days, both included.
const (
	MaxExportDays = 366
	MaxExportRows = 50000
)

// ErrExportTooLarge means the range holds more rows than one export carries.
var ErrExportTooLarge = errors.New("ledger: too many rows for one export")

// ist is India time: the shop's days, weeks, months and years are counted in it.
var ist = time.FixedZone("IST", 5*3600+1800)

// Total is one kind of movement of one metal inside a period.
type Total struct {
	Type        string `json:"type"`
	Metal       string `json:"metal"`
	Count       int64  `json:"count"`
	AmountPaise int64  `json:"amount_paise"`
	QuantityMg  int64  `json:"quantity_mg"`
	Reversed    int64  `json:"reversed_count"`
}

// Sum adds movements up.
type Sum struct {
	Count       int64 `json:"count"`
	AmountPaise int64 `json:"amount_paise"`
	GoldMg      int64 `json:"gold_mg"`
	SilverMg    int64 `json:"silver_mg"`
}

// Period is the shop's money movements from From up to, and not including, To.
type Period struct {
	From      time.Time `json:"from"`
	To        time.Time `json:"to"`
	Purchases Sum       `json:"purchases"` // online, counter and SIP buys
	ByType    []Total   `json:"by_type"`
}

// Metrics is the dashboard view: today, this week (from Monday), this month and this calendar year, in IST.
type Metrics struct {
	Today Period `json:"today"`
	Week  Period `json:"week"`
	Month Period `json:"month"`
	Year  Period `json:"year"`
}

func periodStarts(now time.Time) (today, week, month, year, end time.Time) {
	n := now.In(ist)
	day := func(y int, m time.Month, d int) time.Time { return time.Date(y, m, d, 0, 0, 0, 0, ist) }
	today = day(n.Year(), n.Month(), n.Day())
	week = today.AddDate(0, 0, -((int(n.Weekday()) + 6) % 7))
	return today, week, day(n.Year(), n.Month(), 1), day(n.Year(), 1, 1), today.AddDate(0, 0, 1)
}

// Metrics reads the dashboard numbers of the tenant in ctx as of now.
func (r Reader) Metrics(ctx context.Context, now time.Time) (Metrics, error) {
	var m Metrics
	today, week, month, year, end := periodStarts(now)
	err := r.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := reportdb.New(tx)
		for _, p := range []struct {
			from time.Time
			out  *Period
		}{{today, &m.Today}, {week, &m.Week}, {month, &m.Month}, {year, &m.Year}} {
			rows, err := q.PeriodTotals(ctx, reportdb.PeriodTotalsParams{Since: p.from, Until: end})
			if err != nil {
				return fmt.Errorf("ledger: metrics: %w", err)
			}
			*p.out = Period{From: p.from, To: end, ByType: []Total{}}
			for _, row := range rows {
				p.out.ByType = append(p.out.ByType, Total{Type: row.Type, Metal: row.Metal, Count: row.Movements,
					AmountPaise: row.AmountPaise, QuantityMg: row.QuantityMg, Reversed: row.Reversed})
				if !slices.Contains([]string{"buy_online", "buy_counter", "sip_buy"}, row.Type) {
					continue
				}
				s := &p.out.Purchases
				s.Count += row.Movements
				s.AmountPaise += row.AmountPaise
				if row.Metal == "gold" {
					s.GoldMg += row.QuantityMg
				} else {
					s.SilverMg += row.QuantityMg
				}
			}
		}
		return nil
	})
	return m, err
}

// Export writes the movements of the IST days from..to (both included) as CSV and records who took them. from and
// to are dates at midnight IST. The accountant's file has the phone numbers masked.
func (r Reader) Export(ctx context.Context, w io.Writer, p auth.Principal, from, to time.Time, ip string, now time.Time) error {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return db.ErrNoTenant
	}
	return r.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := reportdb.New(tx).ExportTransactions(ctx, reportdb.ExportTransactionsParams{
			Since: from, Until: to.AddDate(0, 0, 1), MaxRows: MaxExportRows + 1})
		if err != nil {
			return fmt.Errorf("ledger: export: %w", err)
		}
		if len(rows) > MaxExportRows {
			return ErrExportTooLarge
		}
		ids := make([]int64, 0, len(rows))
		for _, row := range rows {
			ids = append(ids, row.CustomerID)
		}
		slices.Sort(ids)
		contacts, err := auth.CustomerContacts(ctx, tx, slices.Compact(ids))
		if err != nil {
			return err
		}
		out := csv.NewWriter(w)
		_ = out.Write([]string{"time_ist", "transaction_uuid", "type", "reversed", "payment_mode", "metal", "quantity_mg",
			"amount_paise", "discount_paise", "rate_paise_g", "customer_uuid", "customer_name", "customer_phone", "note"})
		num := func(n int64) string { return strconv.FormatInt(n, 10) }
		for _, t := range rows {
			c := contacts[t.CustomerID]
			// A withdrawal is a weight: its money columns are empty, not zero. Older ones keep their values.
			amount, rate := num(t.AmountPaise), num(t.RatePaiseG)
			if t.Type == TypeWithdrawal && t.RatePaiseG == 0 {
				amount, rate = "", ""
			}
			_ = out.Write([]string{t.CreatedAt.In(ist).Format(time.RFC3339), t.Uuid, t.Type, strconv.FormatBool(t.Reversed),
				t.PaymentMode, t.Metal, num(t.QuantityMg), amount, num(t.DiscountPaise), rate,
				c.UUID, cell(c.Name), cell(auth.PhoneFor(p, c.Phone)), cell(t.Note)})
		}
		out.Flush()
		if err := out.Error(); err != nil {
			return fmt.Errorf("ledger: write export: %w", err)
		}
		return audit.Append(ctx, tx, tenantID, now, audit.Entry{ActorType: auth.SubjectStaff, ActorID: p.StaffID,
			Action: "transactions_exported", IP: ip, Detail: map[string]any{
				"from": from.Format(time.DateOnly), "to": to.Format(time.DateOnly), "rows": len(rows)}})
	})
}

// cell stops a spreadsheet from running free text as a formula.
func cell(s string) string {
	if s != "" && strings.ContainsRune("=+-@\t\r", rune(s[0])) {
		return "'" + s
	}
	return s
}
