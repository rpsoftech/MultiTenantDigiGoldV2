package invoice

import (
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Routes mounts the document routes on the tenant scoped /v1 router.
//
//	POST /invoices                         customer: issue the invoice of one of their purchases (idempotent: asking again returns it)
//	GET  /invoices                         customer: their invoices, newest first (limit, cursor)
//	GET  /invoices/:uuid                   customer: one invoice
//	POST /invoices/:uuid/download-link     customer: a signed link that expires (ttl_seconds optional)
//	POST /statements                       customer: issue the statement of a closed month (idempotent)
//	GET  /statements                       customer: their statements, newest month first
//	GET  /statements/:uuid                 customer: one statement with its lines
//	POST /statements/:uuid/download-link   customer: a signed link that expires
//	GET  /admin/invoice-settings           owner, accountant: the shop's invoice details
//	PUT  /admin/invoice-settings           owner: save the shop's invoice details
//	GET  /admin/invoices                   owner, accountant: every invoice of the shop (limit, cursor)
//	GET  /admin/invoices/:uuid             owner, accountant: one invoice
//	POST /admin/invoices/:uuid/credit-note owner, accountant: cancel the invoice of a reversed sale (idempotent)
//	POST /admin/invoices/:uuid/download-link owner, accountant: a signed link that expires
//	GET  /documents/:token                 anyone holding the link: the document as a PDF, until the link expires
//
// Issuing needs no Idempotency-Key: a sale has one invoice and a month has one statement, so a repeat finds the first.
func Routes(r fiber.Router, svc *Service, a *auth.Service) {
	h := handlers{svc: svc, log: svc.Log}
	cust := func(path string) fiber.Router { return r.Group(path, a.RequireAuth(), a.RequireCustomer()) }
	staff := func(path string, roles ...string) fiber.Router {
		return r.Group(path, a.RequireAuth(), a.RequireRole(roles...))
	}

	inv := cust("/invoices")
	inv.Post("", h.issue)
	inv.Get("", h.list(false))
	inv.Get("/:uuid", h.get(false))
	inv.Post("/:uuid/download-link", h.link(DocInvoice, false))

	st := cust("/statements")
	st.Post("", h.issueStatement)
	st.Get("", h.listStatements)
	st.Get("/:uuid", h.getStatement)
	st.Post("/:uuid/download-link", h.link(DocStatement, false))

	prof := staff("/admin/invoice-settings", auth.RoleOwner, auth.RoleAccountant)
	prof.Get("", h.getProfile)
	r.Put("/admin/invoice-settings", a.RequireAuth(), a.RequireRole(auth.RoleOwner), h.putProfile)

	adm := staff("/admin/invoices", auth.RoleOwner, auth.RoleAccountant)
	adm.Get("", h.list(true))
	adm.Get("/:uuid", h.get(true))
	adm.Post("/:uuid/credit-note", h.creditNote)
	adm.Post("/:uuid/download-link", auth.RefuseImpersonation, h.link(DocInvoice, true))

	r.Get("/documents/:token", h.download)
}

type handlers struct {
	svc *Service
	log *slog.Logger
}

func actor(c fiber.Ctx, staff bool) Actor {
	p, _ := auth.PrincipalFrom(c.Context())
	if staff {
		return Actor{StaffID: p.StaffID, IP: c.IP()}
	}
	return Actor{CustomerID: p.CustomerID, IP: c.IP()}
}

type taxJSON struct {
	GSTBps       int32 `json:"gst_bps"`
	TaxablePaise int64 `json:"taxable_paise"`
	CGSTPaise    int64 `json:"cgst_paise"`
	SGSTPaise    int64 `json:"sgst_paise"`
	IGSTPaise    int64 `json:"igst_paise"`
}

type partyJSON struct {
	Name    string `json:"name"`
	GSTIN   string `json:"gstin,omitempty"`
	State   string `json:"state_code,omitempty"`
	Address string `json:"address,omitempty"`
}

type invoiceJSON struct {
	UUID            string    `json:"uuid"`
	Kind            string    `json:"kind"`
	Number          string    `json:"number"`
	FiscalYear      string    `json:"fiscal_year"`
	OriginalNumber  string    `json:"original_number,omitempty"`
	TransactionUUID string    `json:"transaction_uuid"`
	IssuedAt        time.Time `json:"issued_at"`
	SupplyAt        time.Time `json:"supply_at"`
	Seller          partyJSON `json:"seller"`
	Buyer           partyJSON `json:"buyer"`
	Metal           string    `json:"metal"`
	HSN             string    `json:"hsn_code"`
	QuantityMg      int64     `json:"quantity_mg"`
	RatePaiseG      int64     `json:"rate_paise_g"`
	GrossPaise      int64     `json:"gross_paise"`
	DiscountPaise   int64     `json:"discount_paise"`
	TotalPaise      int64     `json:"total_paise"`
	Tax             taxJSON   `json:"tax"`
}

func toInvoiceJSON(i Invoice) invoiceJSON {
	return invoiceJSON{UUID: i.UUID, Kind: i.Kind, Number: i.Number, FiscalYear: i.FiscalYear, OriginalNumber: i.OriginalNumber,
		TransactionUUID: i.TransactionUUID, IssuedAt: i.IssuedAt.UTC(), SupplyAt: i.SupplyAt.UTC(),
		Seller: partyJSON{Name: i.SellerName, GSTIN: i.SellerGSTIN, State: i.SellerStateCode, Address: i.SellerAddress},
		Buyer:  partyJSON{Name: i.BuyerName, Address: i.BuyerAddress}, Metal: i.Metal, HSN: i.HSN, QuantityMg: i.QuantityMg,
		RatePaiseG: i.RatePaiseG, GrossPaise: i.GrossPaise, DiscountPaise: i.DiscountPaise, TotalPaise: i.TotalPaise,
		Tax: taxJSON{GSTBps: i.GSTBps, TaxablePaise: i.Tax.TaxablePaise, CGSTPaise: i.Tax.CGSTPaise, SGSTPaise: i.Tax.SGSTPaise, IGSTPaise: i.Tax.IGSTPaise}}
}

type totalsJSON struct {
	OpeningMg int64 `json:"opening_mg"`
	CreditMg  int64 `json:"credit_mg"`
	DebitMg   int64 `json:"debit_mg"`
	ClosingMg int64 `json:"closing_mg"`
}

type lineJSON struct {
	LineNo          int       `json:"line_no"`
	OccurredAt      time.Time `json:"occurred_at"`
	TransactionUUID string    `json:"transaction_uuid"`
	Type            string    `json:"type"`
	Metal           string    `json:"metal"`
	QuantityMg      int64     `json:"quantity_mg"`
	AmountPaise     int64     `json:"amount_paise"`
	RatePaiseG      int64     `json:"rate_paise_g"`
	BalanceMg       int64     `json:"balance_mg"`
}

type statementJSON struct {
	UUID        string     `json:"uuid"`
	Month       string     `json:"month"`
	WindowStart time.Time  `json:"window_start"`
	WindowEnd   time.Time  `json:"window_end"`
	Shop        string     `json:"shop,omitempty"`
	Customer    string     `json:"customer"`
	Gold        totalsJSON `json:"gold"`
	Silver      totalsJSON `json:"silver"`
	IssuedAt    time.Time  `json:"issued_at"`
	Lines       []lineJSON `json:"lines,omitempty"`
}

func toStatementJSON(s Statement) statementJSON {
	out := statementJSON{UUID: s.UUID, Month: s.Month, WindowStart: s.WindowStart.UTC(), WindowEnd: s.WindowEnd.UTC(), Shop: s.SellerName,
		Customer: s.BuyerName, Gold: totalsJSON(s.Gold), Silver: totalsJSON(s.Silver), IssuedAt: s.IssuedAt.UTC()}
	for _, l := range s.Lines {
		out.Lines = append(out.Lines, lineJSON{LineNo: l.LineNo, OccurredAt: l.OccurredAt.UTC(), TransactionUUID: l.TransactionUUID, Type: l.Type,
			Metal: l.Metal, QuantityMg: l.QuantityMg, AmountPaise: l.AmountPaise, RatePaiseG: l.RatePaiseG, BalanceMg: l.BalanceMg})
	}
	return out
}

func (h handlers) fail(c fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, ErrNotFound):
		return txhttp.NotFound(c)
	case errors.Is(err, ErrBadRequest):
		return httpx.Error(c, fiber.StatusBadRequest, "bad_request", err.Error())
	case errors.Is(err, ErrNotConfigured):
		return httpx.Error(c, fiber.StatusUnprocessableEntity, "invoice_not_configured", "this shop has not set its invoice details yet")
	case errors.Is(err, ErrProfileIncomplete):
		return httpx.Error(c, fiber.StatusConflict, "profile_incomplete", "add your name to your profile first")
	case errors.Is(err, ErrNotInvoiceable):
		return httpx.Error(c, fiber.StatusUnprocessableEntity, "not_invoiceable", "this transaction cannot be invoiced")
	case errors.Is(err, ErrNotReversed):
		return httpx.Error(c, fiber.StatusConflict, "not_reversed", "the sale was not reversed, so there is nothing to cancel")
	case errors.Is(err, ErrMonthOpen):
		return httpx.Error(c, fiber.StatusUnprocessableEntity, "month_not_ended", "a statement can be issued once the month has ended")
	case errors.Is(err, ErrLinks):
		return httpx.Error(c, fiber.StatusServiceUnavailable, "links_unavailable", "download links are not available right now")
	case errors.Is(err, db.ErrNoTenant):
		return httpx.Error(c, fiber.StatusUnauthorized, "unauthorized", "unauthorized")
	}
	return txhttp.Internal(c, h.log, err)
}

func (h handlers) issue(c fiber.Ctx) error {
	var in struct {
		TransactionUUID string `json:"transaction_uuid"`
	}
	if c.Bind().JSON(&in) != nil || in.TransactionUUID == "" {
		return txhttp.BadBody(c)
	}
	inv, err := h.svc.IssueInvoice(c.Context(), actor(c, false), in.TransactionUUID)
	if err != nil {
		return h.fail(c, err)
	}
	status := fiber.StatusCreated
	if inv.Replayed {
		status = fiber.StatusOK
	}
	return c.Status(status).JSON(toInvoiceJSON(inv))
}

func (h handlers) list(staff bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		limit := 0
		var err error
		if v := c.Query("limit"); v != "" {
			if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > MaxListLimit {
				return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "limit must be between 1 and "+strconv.Itoa(MaxListLimit))
			}
		}
		var after *Cursor
		if v := c.Query("cursor"); v != "" {
			cur, err := ParseCursor(v)
			if err != nil {
				return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "cursor is not valid")
			}
			after = &cur
		}
		rows, next, err := h.svc.ListInvoices(c.Context(), actor(c, staff), limit, after)
		if err != nil {
			return h.fail(c, err)
		}
		items := make([]invoiceJSON, 0, len(rows))
		for _, r := range rows {
			items = append(items, toInvoiceJSON(r))
		}
		body := fiber.Map{"items": items}
		if next != nil {
			body["next_cursor"] = next.Encode()
		}
		return c.JSON(body)
	}
}

func (h handlers) get(staff bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		inv, err := h.svc.Invoice(c.Context(), actor(c, staff), c.Params("uuid"))
		if err != nil {
			return h.fail(c, err)
		}
		return c.JSON(toInvoiceJSON(inv))
	}
}

func (h handlers) creditNote(c fiber.Ctx) error {
	inv, err := h.svc.IssueCreditNote(c.Context(), actor(c, true), c.Params("uuid"))
	if err != nil {
		return h.fail(c, err)
	}
	status := fiber.StatusCreated
	if inv.Replayed {
		status = fiber.StatusOK
	}
	return c.Status(status).JSON(toInvoiceJSON(inv))
}

func (h handlers) link(doc string, staff bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		var in struct {
			TTLSeconds int `json:"ttl_seconds"`
		}
		if len(c.Body()) > 0 && c.Bind().JSON(&in) != nil {
			return txhttp.BadBody(c)
		}
		if in.TTLSeconds < 0 {
			return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "ttl_seconds cannot be negative")
		}
		l, err := h.svc.NewLink(c.Context(), actor(c, staff), doc, c.Params("uuid"), time.Duration(in.TTLSeconds)*time.Second)
		if err != nil {
			return h.fail(c, err)
		}
		return c.JSON(fiber.Map{"url": "/v1/documents/" + l.Token, "expires_at": l.Expires.UTC()})
	}
}

func (h handlers) issueStatement(c fiber.Ctx) error {
	var in struct {
		Month string `json:"month"`
	}
	if c.Bind().JSON(&in) != nil || in.Month == "" {
		return txhttp.BadBody(c)
	}
	st, err := h.svc.IssueStatement(c.Context(), actor(c, false), in.Month)
	if err != nil {
		return h.fail(c, err)
	}
	status := fiber.StatusCreated
	if st.Replayed {
		status = fiber.StatusOK
	}
	return c.Status(status).JSON(toStatementJSON(st))
}

func (h handlers) listStatements(c fiber.Ctx) error {
	limit := 0
	if v := c.Query("limit"); v != "" {
		var err error
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > MaxListLimit {
			return httpx.Error(c, fiber.StatusBadRequest, "bad_request", "limit must be between 1 and "+strconv.Itoa(MaxListLimit))
		}
	}
	rows, err := h.svc.ListStatements(c.Context(), actor(c, false), limit)
	if err != nil {
		return h.fail(c, err)
	}
	items := make([]statementJSON, 0, len(rows))
	for _, r := range rows {
		items = append(items, toStatementJSON(r))
	}
	return c.JSON(fiber.Map{"items": items})
}

func (h handlers) getStatement(c fiber.Ctx) error {
	st, err := h.svc.Statement(c.Context(), actor(c, false), c.Params("uuid"))
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(toStatementJSON(st))
}

type profileJSON struct {
	LegalName     string    `json:"legal_name"`
	GSTIN         string    `json:"gstin"`
	StateCode     string    `json:"state_code"`
	Address       string    `json:"address"`
	InvoicePrefix string    `json:"invoice_prefix"`
	UpdatedAt     time.Time `json:"updated_at,omitempty"`
}

func (h handlers) getProfile(c fiber.Ctx) error {
	p, err := h.svc.Profile(c.Context())
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(profileJSON{p.LegalName, p.GSTIN, p.StateCode, p.Address, p.InvoicePrefix, p.UpdatedAt.UTC()})
}

func (h handlers) putProfile(c fiber.Ctx) error {
	var in profileJSON
	if c.Bind().JSON(&in) != nil {
		return txhttp.BadBody(c)
	}
	p, err := h.svc.SetProfile(c.Context(), actor(c, true), Profile{LegalName: in.LegalName, GSTIN: in.GSTIN, StateCode: in.StateCode,
		Address: in.Address, InvoicePrefix: in.InvoicePrefix})
	if err != nil {
		return h.fail(c, err)
	}
	return c.JSON(profileJSON{p.LegalName, p.GSTIN, p.StateCode, p.Address, p.InvoicePrefix, p.UpdatedAt.UTC()})
}

func (h handlers) download(c fiber.Ctx) error {
	name, pdf, err := h.svc.Download(c.Context(), c.Params("token"))
	if err != nil {
		return h.fail(c, err)
	}
	c.Set(fiber.HeaderContentType, "application/pdf")
	c.Set(fiber.HeaderContentDisposition, `attachment; filename="`+name+`"`)
	c.Set(fiber.HeaderCacheControl, "private, no-store")
	c.Set("X-Content-Type-Options", "nosniff")
	return c.Send(pdf)
}
