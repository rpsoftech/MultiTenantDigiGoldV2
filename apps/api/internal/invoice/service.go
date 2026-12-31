package invoice

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/audit"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/invoice/invoicedb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/tenancy"
)

// List limits.
const (
	DefaultListLimit = 50
	MaxListLimit     = 200
)

// Service issues and reads documents. Every call runs inside the tenant's own transaction, so a document of another
// tenant is never visible, whatever uuid is asked for.
type Service struct {
	DB  *db.Pool
	Log *slog.Logger
	// Signer makes the download links. Without a key (Key shorter than 32 bytes) links are refused.
	Signer Signer
	// Now is the clock. Nil means time.Now.
	Now func() time.Time
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

// Actor says who asks. A customer has CustomerID set and sees only their own documents; staff have StaffID set and
// see the whole tenant.
type Actor struct {
	CustomerID int64
	StaffID    int64
	IP         string
}

func (a Actor) auditEntry(action, entity string, id int64, detail map[string]any) audit.Entry {
	e := audit.Entry{Action: action, Entity: entity, EntityID: id, IP: a.IP, Detail: detail}
	if a.StaffID > 0 {
		e.ActorType, e.ActorID = "staff", a.StaffID
	} else {
		e.ActorType, e.ActorID = "customer", a.CustomerID
	}
	return e
}

func tenantOf(ctx context.Context) (int64, error) {
	id, ok := db.TenantID(ctx)
	if !ok {
		return 0, db.ErrNoTenant
	}
	return id, nil
}

func buyerName(first, last *string) string {
	if name := fullName(first, last); name != "" {
		return name
	}
	return "Customer"
}

// fullName is empty until the customer gave a name.
func fullName(first, last *string) string {
	var parts []string
	for _, p := range []*string{first, last} {
		if p != nil && strings.TrimSpace(*p) != "" {
			parts = append(parts, strings.TrimSpace(*p))
		}
	}
	return strings.Join(parts, " ")
}

func deref(p *string) string {
	if p == nil {
		return ""
	}
	return strings.TrimSpace(*p)
}

// ---------------------------------------------------------------- profile

var (
	gstinPattern = func(s string) bool {
		if len(s) != 15 {
			return false
		}
		for i, c := range s {
			digit, upper := c >= '0' && c <= '9', c >= 'A' && c <= 'Z'
			switch {
			case i < 2, i >= 7 && i < 11:
				if !digit {
					return false
				}
			case i >= 2 && i < 7, i == 11:
				if !upper {
					return false
				}
			case i == 12:
				if !(digit && c != '0') && !upper {
					return false
				}
			case i == 13:
				if c != 'Z' {
					return false
				}
			default:
				if !digit && !upper {
					return false
				}
			}
		}
		return true
	}
	prefixPattern = func(s string) bool {
		if len(s) < 1 || len(s) > 3 {
			return false
		}
		for _, c := range s {
			if !(c >= '0' && c <= '9') && !(c >= 'A' && c <= 'Z') {
				return false
			}
		}
		return true
	}
)

// Validate checks a profile as the shop owner typed it.
func (p Profile) Validate() error {
	switch {
	case strings.TrimSpace(p.LegalName) == "" || len(p.LegalName) > 200:
		return fmt.Errorf("%w: legal_name is required (up to 200 characters)", ErrBadRequest)
	case !gstinPattern(p.GSTIN):
		return fmt.Errorf("%w: gstin must be 15 characters in the GSTIN format", ErrBadRequest)
	case p.StateCode != p.GSTIN[:2]:
		return fmt.Errorf("%w: state_code must be the first two digits of the gstin", ErrBadRequest)
	case strings.TrimSpace(p.Address) == "" || len(p.Address) > 500:
		return fmt.Errorf("%w: address is required (up to 500 characters)", ErrBadRequest)
	case !prefixPattern(p.InvoicePrefix):
		return fmt.Errorf("%w: invoice_prefix must be 1 to 3 capital letters or digits", ErrBadRequest)
	}
	return nil
}

func toProfile(r invoicedb.InvoiceProfile) Profile {
	return Profile{LegalName: r.LegalName, GSTIN: r.Gstin, StateCode: r.StateCode, Address: r.Address, InvoicePrefix: r.InvoicePrefix, UpdatedAt: r.UpdatedAt}
}

// Profile returns the tenant's invoice details, or ErrNotFound when they were never set.
func (s *Service) Profile(ctx context.Context) (Profile, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return Profile{}, err
	}
	var out Profile
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r, err := invoicedb.New(tx).GetProfile(ctx, tenantID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		out = toProfile(r)
		return err
	})
	return out, err
}

// SetProfile saves the tenant's invoice details. Documents already issued keep the values they were issued with.
func (s *Service) SetProfile(ctx context.Context, a Actor, p Profile) (Profile, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return Profile{}, err
	}
	p.LegalName, p.Address = strings.TrimSpace(p.LegalName), strings.TrimSpace(p.Address)
	if err := p.Validate(); err != nil {
		return Profile{}, err
	}
	var out Profile
	now := s.now()
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		r, err := invoicedb.New(tx).UpsertProfile(ctx, invoicedb.UpsertProfileParams{TenantID: tenantID, LegalName: p.LegalName, Gstin: p.GSTIN,
			StateCode: p.StateCode, Address: p.Address, InvoicePrefix: p.InvoicePrefix, Now: now})
		if err != nil {
			return err
		}
		out = toProfile(r)
		return audit.Append(ctx, tx, tenantID, now, a.auditEntry("invoice_profile.saved", "invoice_profile", r.ID,
			map[string]any{"gstin": p.GSTIN, "invoice_prefix": p.InvoicePrefix}))
	})
	return out, err
}

// ---------------------------------------------------------------- invoices

// IssueInvoice issues the tax invoice of a completed purchase. The transaction is named by its public uuid. Asking
// again returns the invoice issued first (Replayed is true) and takes no new number. A customer can invoice only
// their own purchases.
func (s *Service) IssueInvoice(ctx context.Context, a Actor, transactionUUID string) (Invoice, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return Invoice{}, err
	}
	if _, err := uuid.Parse(transactionUUID); err != nil {
		return Invoice{}, fmt.Errorf("%w: transaction_uuid", ErrBadRequest)
	}
	var out Invoice
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := invoicedb.New(tx)
		if err := q.LockDocument(ctx, fmt.Sprintf("invoice:%d:%s", tenantID, transactionUUID)); err != nil {
			return err
		}
		sale, err := q.GetSale(ctx, invoicedb.GetSaleParams{TenantID: tenantID, TransactionUuid: transactionUUID, CustomerID: a.CustomerID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if prev, err := q.GetInvoiceBySale(ctx, invoicedb.GetInvoiceBySaleParams{TenantID: tenantID, TransactionID: sale.ID, Kind: KindInvoice}); err == nil {
			out = fromRow(prev)
			out.Replayed = true
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		switch sale.TxnType {
		case "buy_online", "buy_counter", "sip_buy":
		default:
			return ErrNotInvoiceable
		}
		if sale.Status != "completed" || sale.Reversed || sale.QuantityMg <= 0 || sale.AmountPaise <= 0 {
			return ErrNotInvoiceable
		}
		prof, err := q.GetProfile(ctx, tenantID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotConfigured
		}
		if err != nil {
			return err
		}
		// A GST invoice names its buyer. Checked before a number is taken, so none is used up.
		buyer := fullName(sale.FirstName, sale.LastName)
		if buyer == "" {
			return ErrProfileIncomplete
		}
		now := s.now()
		fy := FiscalYear(now)
		seq, err := q.NextNumber(ctx, invoicedb.NextNumberParams{TenantID: tenantID, Series: KindInvoice, FiscalYear: fy})
		if err != nil {
			return err
		}
		tax := SplitTax(sale.AmountPaise, int64(sale.GstBps))
		row, err := q.InsertInvoice(ctx, invoicedb.InsertInvoiceParams{
			TenantID: tenantID, CustomerID: sale.CustomerID, TransactionID: sale.ID, TransactionUuid: sale.TransactionUuid, Kind: KindInvoice,
			FiscalYear: fy, Seq: seq, Number: Number(KindInvoice, prof.InvoicePrefix, fy, int(seq)), IssuedAt: now, SupplyAt: sale.CreatedAt,
			SellerLegalName: prof.LegalName, SellerGstin: prof.Gstin, SellerStateCode: prof.StateCode, SellerAddress: prof.Address,
			BuyerName: buyer, BuyerAddress: deref(sale.Address), Metal: sale.Metal, HsnCode: HSN(sale.Metal),
			QuantityMg: sale.QuantityMg, RatePaiseG: sale.RatePaiseG, GrossPaise: sale.AmountPaise + sale.DiscountPaise,
			DiscountPaise: sale.DiscountPaise, TotalPaise: sale.AmountPaise, GstBps: sale.GstBps, TaxablePaise: tax.TaxablePaise,
			CgstPaise: tax.CGSTPaise, SgstPaise: tax.SGSTPaise, IgstPaise: tax.IGSTPaise,
		})
		if err != nil {
			return err
		}
		out = fromRow(row)
		return audit.Append(ctx, tx, tenantID, now, a.auditEntry("invoice.issued", "invoice", row.ID,
			map[string]any{"number": row.Number, "transaction": transactionUUID, "total_paise": row.TotalPaise}))
	})
	return out, err
}

// IssueCreditNote cancels an invoice whose sale the ledger has reversed. It is a new document with its own number
// in the credit note series and the same amounts and seller details as the invoice. Asking again returns the first one.
func (s *Service) IssueCreditNote(ctx context.Context, a Actor, invoiceUUID string) (Invoice, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return Invoice{}, err
	}
	if _, err := uuid.Parse(invoiceUUID); err != nil {
		return Invoice{}, ErrNotFound
	}
	var out Invoice
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := invoicedb.New(tx)
		orig, err := q.GetInvoice(ctx, invoicedb.GetInvoiceParams{TenantID: tenantID, Uuid: invoiceUUID})
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && orig.Kind != KindInvoice) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := q.LockDocument(ctx, fmt.Sprintf("invoice:%d:%s", tenantID, orig.TransactionUuid)); err != nil {
			return err
		}
		if prev, err := q.GetInvoiceBySale(ctx, invoicedb.GetInvoiceBySaleParams{TenantID: tenantID, TransactionID: orig.TransactionID, Kind: KindCreditNote}); err == nil {
			out = fromRow(prev)
			out.OriginalNumber = orig.Number
			out.Replayed = true
			return nil
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		sale, err := q.GetSale(ctx, invoicedb.GetSaleParams{TenantID: tenantID, TransactionUuid: orig.TransactionUuid})
		if err != nil {
			return err
		}
		if !sale.Reversed {
			return ErrNotReversed
		}
		now := s.now()
		fy := FiscalYear(now)
		seq, err := q.NextNumber(ctx, invoicedb.NextNumberParams{TenantID: tenantID, Series: KindCreditNote, FiscalYear: fy})
		if err != nil {
			return err
		}
		prefix, _, _ := strings.Cut(orig.Number, "/")
		row, err := q.InsertInvoice(ctx, invoicedb.InsertInvoiceParams{
			TenantID: tenantID, CustomerID: orig.CustomerID, TransactionID: orig.TransactionID, TransactionUuid: orig.TransactionUuid,
			Kind: KindCreditNote, FiscalYear: fy, Seq: seq, Number: Number(KindCreditNote, prefix, fy, int(seq)), OriginalInvoiceID: &orig.ID,
			IssuedAt: now, SupplyAt: orig.SupplyAt, SellerLegalName: orig.SellerLegalName, SellerGstin: orig.SellerGstin,
			SellerStateCode: orig.SellerStateCode, SellerAddress: orig.SellerAddress, BuyerName: orig.BuyerName, BuyerAddress: orig.BuyerAddress,
			Metal: string(orig.Metal), HsnCode: orig.HsnCode, QuantityMg: orig.QuantityMg, RatePaiseG: orig.RatePaiseG, GrossPaise: orig.GrossPaise,
			DiscountPaise: orig.DiscountPaise, TotalPaise: orig.TotalPaise, GstBps: orig.GstBps, TaxablePaise: orig.TaxablePaise,
			CgstPaise: orig.CgstPaise, SgstPaise: orig.SgstPaise, IgstPaise: orig.IgstPaise,
		})
		if err != nil {
			return err
		}
		out = fromRow(row)
		out.OriginalNumber = orig.Number
		return audit.Append(ctx, tx, tenantID, now, a.auditEntry("credit_note.issued", "invoice", row.ID,
			map[string]any{"number": row.Number, "invoice": orig.Number, "total_paise": row.TotalPaise}))
	})
	return out, err
}

// Invoice reads one document. A customer sees only their own; anything else is ErrNotFound.
func (s *Service) Invoice(ctx context.Context, a Actor, invoiceUUID string) (Invoice, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return Invoice{}, err
	}
	if _, err := uuid.Parse(invoiceUUID); err != nil {
		return Invoice{}, ErrNotFound
	}
	var out Invoice
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := invoicedb.New(tx)
		r, err := q.GetInvoice(ctx, invoicedb.GetInvoiceParams{TenantID: tenantID, Uuid: invoiceUUID, CustomerID: a.CustomerID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out = fromRow(r)
		if r.OriginalInvoiceID != nil {
			o, err := q.GetInvoiceByID(ctx, invoicedb.GetInvoiceByIDParams{TenantID: tenantID, ID: *r.OriginalInvoiceID})
			if err != nil {
				return err
			}
			out.OriginalNumber = o.Number
		}
		return nil
	})
	return out, err
}

// ErrBadCursor is a page cursor that this server did not make, or that was changed.
var ErrBadCursor = errors.New("invoice: cursor is not valid")

// Cursor is the position after the last document of a page: where to continue. It is opaque to clients (base64 of the
// issue time and the public uuid) and never holds an internal id.
type Cursor struct {
	At   time.Time
	UUID string
}

// Encode writes the cursor as a URL safe string.
func (c Cursor) Encode() string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(c.At.UTC().UnixMicro(), 10) + "|" + c.UUID))
}

// ParseCursor reads what Encode wrote. Anything else is ErrBadCursor.
func ParseCursor(s string) (Cursor, error) {
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(s) > 200 {
		return Cursor{}, ErrBadCursor
	}
	micro, id, ok := strings.Cut(string(raw), "|")
	n, perr := strconv.ParseInt(micro, 10, 64)
	if _, uerr := uuid.Parse(id); !ok || perr != nil || uerr != nil || n <= 0 {
		return Cursor{}, ErrBadCursor
	}
	return Cursor{At: time.UnixMicro(n).UTC(), UUID: strings.ToLower(id)}, nil
}

// ListInvoices lists documents newest first (issue time, then uuid, so documents issued at the same instant keep a stable
// order). A customer sees their own; staff see the tenant's. after is where the previous page ended, nil for the first
// page; the second result is the cursor of the next page, nil at the end. A credit note carries the number of its invoice.
func (s *Service) ListInvoices(ctx context.Context, a Actor, limit int, after *Cursor) ([]Invoice, *Cursor, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return nil, nil, err
	}
	if limit <= 0 {
		limit = DefaultListLimit
	}
	limit = min(limit, MaxListLimit)
	var out []Invoice
	var next *Cursor
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		p := invoicedb.ListInvoicesParams{TenantID: tenantID, CustomerID: a.CustomerID, MaxRows: int32(limit + 1)}
		if after != nil {
			p.BeforeAt, p.BeforeUuid = &after.At, &after.UUID
		}
		rows, err := invoicedb.New(tx).ListInvoices(ctx, p)
		if err != nil {
			return err
		}
		if len(rows) > limit {
			last := rows[limit-1].Invoice
			next = &Cursor{At: last.IssuedAt, UUID: last.Uuid}
			rows = rows[:limit]
		}
		for _, r := range rows {
			inv := fromRow(r.Invoice)
			inv.OriginalNumber = deref(r.OriginalNumber)
			out = append(out, inv)
		}
		return nil
	})
	return out, next, err
}

// ---------------------------------------------------------------- statements

// IssueStatement issues the statement of one closed month for a customer. The month is in India time. Asking again
// returns the statement issued first.
func (s *Service) IssueStatement(ctx context.Context, a Actor, month string) (Statement, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return Statement{}, err
	}
	if a.CustomerID <= 0 {
		return Statement{}, ErrNotFound
	}
	m, err := ParseMonth(month)
	if err != nil {
		return Statement{}, fmt.Errorf("%w: %v", ErrBadRequest, err)
	}
	now := s.now()
	if now.Before(m.End()) {
		return Statement{}, ErrMonthOpen
	}
	var out Statement
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := invoicedb.New(tx)
		if err := q.LockDocument(ctx, fmt.Sprintf("statement:%d:%d:%s", tenantID, a.CustomerID, m)); err != nil {
			return err
		}
		period := time.Date(m.Year, time.Month(m.Month), 1, 0, 0, 0, 0, time.UTC)
		if prev, err := q.GetStatementByPeriod(ctx, invoicedb.GetStatementByPeriodParams{TenantID: tenantID, CustomerID: a.CustomerID, PeriodStart: period}); err == nil {
			out, err = loadStatement(ctx, q, tenantID, prev)
			out.Replayed = true
			return err
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		cust, err := q.GetCustomerRef(ctx, invoicedb.GetCustomerRefParams{TenantID: tenantID, ID: a.CustomerID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		seller := ""
		if p, err := q.GetProfile(ctx, tenantID); err == nil {
			seller = p.LegalName
		} else if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		start, end := m.Start().UTC(), m.End().UTC()
		opening, err := q.StatementOpening(ctx, invoicedb.StatementOpeningParams{TenantID: tenantID, CustomerID: a.CustomerID, WindowStart: start})
		if err != nil {
			return err
		}
		entries, err := q.StatementEntries(ctx, invoicedb.StatementEntriesParams{TenantID: tenantID, CustomerID: a.CustomerID, WindowStart: start, WindowEnd: end})
		if err != nil {
			return err
		}
		totals := map[string]*MetalTotals{"gold": {}, "silver": {}}
		for _, o := range opening {
			if t, ok := totals[o.Metal]; ok {
				t.OpeningMg, t.ClosingMg = o.BalanceMg, o.BalanceMg
			}
		}
		lines := make([]StatementLine, 0, len(entries))
		for i, e := range entries {
			t := totals[e.Metal]
			t.ClosingMg += e.QuantityMg
			if e.QuantityMg > 0 {
				t.CreditMg += e.QuantityMg
			} else {
				t.DebitMg += e.QuantityMg
			}
			lines = append(lines, StatementLine{LineNo: i + 1, OccurredAt: e.CreatedAt, TransactionUUID: e.TransactionUuid, EntryUUID: e.EntryUuid,
				Type: e.TxnType, Metal: e.Metal, QuantityMg: e.QuantityMg, AmountPaise: e.AmountPaise, RatePaiseG: e.RatePaiseG, BalanceMg: t.ClosingMg})
		}
		g, sv := totals["gold"], totals["silver"]
		row, err := q.InsertStatement(ctx, invoicedb.InsertStatementParams{TenantID: tenantID, CustomerID: a.CustomerID, PeriodStart: period,
			WindowStart: start, WindowEnd: end, SellerName: seller, BuyerName: buyerName(cust.FirstName, cust.LastName),
			GoldOpeningMg: g.OpeningMg, GoldCreditMg: g.CreditMg, GoldDebitMg: g.DebitMg, GoldClosingMg: g.ClosingMg,
			SilverOpeningMg: sv.OpeningMg, SilverCreditMg: sv.CreditMg, SilverDebitMg: sv.DebitMg, SilverClosingMg: sv.ClosingMg,
			LineCount: int32(len(lines)), IssuedAt: now})
		if err != nil {
			return err
		}
		for _, l := range lines {
			if err := q.InsertStatementLine(ctx, invoicedb.InsertStatementLineParams{TenantID: tenantID, StatementID: row.ID, LineNo: int32(l.LineNo),
				OccurredAt: l.OccurredAt, TransactionUuid: l.TransactionUUID, EntryUuid: l.EntryUUID, TxnType: l.Type, Metal: l.Metal,
				QuantityMg: l.QuantityMg, AmountPaise: l.AmountPaise, RatePaiseG: l.RatePaiseG, BalanceMg: l.BalanceMg}); err != nil {
				return err
			}
		}
		out = toStatement(row)
		out.Lines = lines
		return audit.Append(ctx, tx, tenantID, now, a.auditEntry("statement.issued", "statement", row.ID,
			map[string]any{"month": m.String(), "lines": len(lines)}))
	})
	return out, err
}

func toStatement(r invoicedb.Statement) Statement {
	return Statement{UUID: r.Uuid, Month: Month{r.PeriodStart.Year(), int(r.PeriodStart.Month())}.String(), WindowStart: r.WindowStart, WindowEnd: r.WindowEnd,
		SellerName: r.SellerName, BuyerName: r.BuyerName, IssuedAt: r.IssuedAt,
		Gold:   MetalTotals{r.GoldOpeningMg, r.GoldCreditMg, r.GoldDebitMg, r.GoldClosingMg},
		Silver: MetalTotals{r.SilverOpeningMg, r.SilverCreditMg, r.SilverDebitMg, r.SilverClosingMg}, Lines: []StatementLine{}}
}

func loadStatement(ctx context.Context, q *invoicedb.Queries, tenantID int64, r invoicedb.Statement) (Statement, error) {
	out := toStatement(r)
	rows, err := q.ListStatementLines(ctx, invoicedb.ListStatementLinesParams{TenantID: tenantID, StatementID: r.ID})
	if err != nil {
		return Statement{}, err
	}
	for _, l := range rows {
		out.Lines = append(out.Lines, StatementLine{LineNo: int(l.LineNo), OccurredAt: l.OccurredAt, TransactionUUID: l.TransactionUuid, EntryUUID: l.EntryUuid,
			Type: l.TxnType, Metal: l.Metal, QuantityMg: l.QuantityMg, AmountPaise: l.AmountPaise, RatePaiseG: l.RatePaiseG, BalanceMg: l.BalanceMg})
	}
	return out, nil
}

// Statement reads one statement with its lines. A customer sees only their own.
func (s *Service) Statement(ctx context.Context, a Actor, statementUUID string) (Statement, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return Statement{}, err
	}
	if _, err := uuid.Parse(statementUUID); err != nil {
		return Statement{}, ErrNotFound
	}
	var out Statement
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := invoicedb.New(tx)
		r, err := q.GetStatement(ctx, invoicedb.GetStatementParams{TenantID: tenantID, Uuid: statementUUID, CustomerID: a.CustomerID})
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		out, err = loadStatement(ctx, q, tenantID, r)
		return err
	})
	return out, err
}

// ListStatements lists a customer's statements, newest month first, without their lines.
func (s *Service) ListStatements(ctx context.Context, a Actor, limit int) ([]Statement, error) {
	tenantID, err := tenantOf(ctx)
	if err != nil {
		return nil, err
	}
	if a.CustomerID <= 0 {
		return nil, ErrNotFound
	}
	if limit <= 0 {
		limit = DefaultListLimit
	}
	limit = min(limit, MaxListLimit)
	var out []Statement
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := invoicedb.New(tx).ListStatements(ctx, invoicedb.ListStatementsParams{TenantID: tenantID, CustomerID: a.CustomerID, MaxRows: int32(limit)})
		for _, r := range rows {
			out = append(out, toStatement(r))
		}
		return err
	})
	return out, err
}

// ---------------------------------------------------------------- download links

// Link is a signed, expiring address of one document.
type Link struct {
	Token   string
	Expires time.Time
}

// NewLink makes a download link for a document the actor may read. ttl is clamped to [MinLinkTTL, MaxLinkTTL]; zero
// means DefaultLinkTTL. The check that the document exists and belongs to the actor runs first, so a link is never
// made for someone else's document.
func (s *Service) NewLink(ctx context.Context, a Actor, doc, docUUID string, ttl time.Duration) (Link, error) {
	if err := auth.CheckNotImpersonating(ctx); err != nil {
		return Link{}, err
	}
	if len(s.Signer.Key) < 32 {
		return Link{}, ErrLinks
	}
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return Link{}, db.ErrNoTenant
	}
	var err error
	switch doc {
	case DocInvoice:
		_, err = s.Invoice(ctx, a, docUUID)
	case DocStatement:
		_, err = s.Statement(ctx, a, docUUID)
	default:
		err = ErrNotFound
	}
	if err != nil {
		return Link{}, err
	}
	switch {
	case ttl <= 0:
		ttl = DefaultLinkTTL
	case ttl < MinLinkTTL:
		ttl = MinLinkTTL
	case ttl > MaxLinkTTL:
		ttl = MaxLinkTTL
	}
	exp := s.now().Add(ttl).Truncate(time.Second)
	return Link{Token: s.Signer.Sign(LinkTarget{TenantUUID: t.UUID, Doc: doc, UUID: docUUID, Expires: exp}), Expires: exp}, nil
}

// Download checks a link and returns the document as a PDF with a file name. The link must belong to the tenant of
// the request host. Every failure of the link itself is ErrNotFound, so a guess learns nothing about why.
func (s *Service) Download(ctx context.Context, token string) (name string, pdf []byte, err error) {
	if len(s.Signer.Key) < 32 {
		return "", nil, ErrLinks
	}
	t, ok := tenancy.FromContext(ctx)
	if !ok {
		return "", nil, db.ErrNoTenant
	}
	target, err := s.Signer.Verify(token, s.now())
	if err != nil || target.TenantUUID != t.UUID {
		return "", nil, ErrNotFound
	}
	// The link already proved the document was meant for this reader, so staff scope (CustomerID 0) is used to load it.
	switch target.Doc {
	case DocInvoice:
		inv, err := s.Invoice(ctx, Actor{}, target.UUID)
		if err != nil {
			return "", nil, err
		}
		return strings.ReplaceAll(inv.Number, "/", "-") + ".pdf", RenderInvoice(inv), nil
	default:
		st, err := s.Statement(ctx, Actor{}, target.UUID)
		if err != nil {
			return "", nil, err
		}
		return "statement-" + st.Month + ".pdf", RenderStatement(st), nil
	}
}
