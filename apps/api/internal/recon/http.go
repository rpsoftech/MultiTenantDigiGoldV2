package recon

import (
	"errors"
	"log/slog"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Routes mounts the read routes of the reports on the tenant scoped /v1 router. The shop owner and the accountant
// may read; nobody can change a report through the API. Every query runs inside the tenant's own transaction, so a
// report of another tenant is never visible, whatever uuid is asked for.
//
//	GET /admin/reconciliation/reports                    the current report of each day (from, to, limit)
//	GET /admin/reconciliation/reports/:uuid              one report with its findings
//	GET /admin/reconciliation/days/:date/versions        every version of one business day
func Routes(r fiber.Router, svc *Service, a *auth.Service) {
	h := handlers{svc: svc, log: svc.Log}
	g := r.Group("/admin/reconciliation", a.RequireAuth(), a.RequireRole(auth.RoleOwner, auth.RoleAccountant))
	g.Get("/reports", h.list)
	g.Get("/reports/:uuid", h.get)
	g.Get("/days/:date/versions", h.versions)
}

type handlers struct {
	svc *Service
	log *slog.Logger
}

type findingJSON struct {
	UUID              string `json:"uuid"`
	Type              string `json:"type"`
	Severity          string `json:"severity"`
	Provider          string `json:"provider"`
	ProviderPaymentID string `json:"provider_payment_id"`
	PurchaseUUID      string `json:"purchase_uuid,omitempty"`
	PaymentUUID       string `json:"payment_uuid,omitempty"`
	TransactionUUID   string `json:"transaction_uuid,omitempty"`
	Metal             string `json:"metal,omitempty"`
	ExpectedPaise     *int64 `json:"expected_paise,omitempty"`
	ActualPaise       *int64 `json:"actual_paise,omitempty"`
	ExpectedMg        *int64 `json:"expected_mg,omitempty"`
	ActualMg          *int64 `json:"actual_mg,omitempty"`
}

type reportJSON struct {
	UUID         string        `json:"uuid"`
	BusinessDate string        `json:"business_date"`
	Version      int           `json:"version"`
	IsCurrent    bool          `json:"is_current"`
	Status       string        `json:"status"`
	GatewayCheck string        `json:"gateway_check"`
	VendorCheck  string        `json:"vendor_check"`
	Provider     string        `json:"provider,omitempty"`
	FailureCode  string        `json:"failure_code,omitempty"`
	WindowStart  time.Time     `json:"window_start"`
	WindowEnd    time.Time     `json:"window_end"`
	GeneratedAt  time.Time     `json:"generated_at"`
	Summary      Summary       `json:"summary"`
	Findings     []findingJSON `json:"findings,omitempty"`
}

func toJSON(r Report) reportJSON {
	out := reportJSON{UUID: r.UUID, BusinessDate: r.BusinessDate, Version: r.Version, IsCurrent: r.IsCurrent, Status: r.Status,
		GatewayCheck: r.GatewayCheck, VendorCheck: r.VendorCheck, Provider: r.Provider, FailureCode: r.FailureCode,
		WindowStart: r.WindowStart.UTC(), WindowEnd: r.WindowEnd.UTC(), GeneratedAt: r.GeneratedAt.UTC(), Summary: r.Summary}
	for _, f := range r.Findings {
		out.Findings = append(out.Findings, findingJSON{UUID: f.UUID, Type: f.Type, Severity: f.Severity, Provider: f.Provider,
			ProviderPaymentID: f.ProviderPaymentID, PurchaseUUID: f.PurchaseUUID, PaymentUUID: f.PaymentUUID, TransactionUUID: f.TransactionUUID,
			Metal: f.Metal, ExpectedPaise: f.ExpectedPaise, ActualPaise: f.ActualPaise, ExpectedMg: f.ExpectedMg, ActualMg: f.ActualMg})
	}
	return out
}

func badRequest(c fiber.Ctx, msg string) error {
	return httpx.Error(c, fiber.StatusBadRequest, "bad_request", msg)
}

func (h handlers) list(c fiber.Ctx) error {
	today := DayOf(h.svc.now())
	from, to := today.AddDays(-DefaultListLimit), today
	var err error
	if v := c.Query("from"); v != "" {
		if from, err = ParseDay(v); err != nil {
			return badRequest(c, "from must be a date, YYYY-MM-DD")
		}
	}
	if v := c.Query("to"); v != "" {
		if to, err = ParseDay(v); err != nil {
			return badRequest(c, "to must be a date, YYYY-MM-DD")
		}
	}
	limit := 0
	if v := c.Query("limit"); v != "" {
		if limit, err = strconv.Atoi(v); err != nil || limit < 1 || limit > MaxListLimit {
			return badRequest(c, "limit must be between 1 and "+strconv.Itoa(MaxListLimit))
		}
	}
	rows, err := h.svc.List(c.Context(), from, to, limit)
	if err != nil {
		return txhttp.Internal(c, h.log, err)
	}
	out := make([]reportJSON, 0, len(rows))
	for _, r := range rows {
		out = append(out, toJSON(r))
	}
	return c.JSON(fiber.Map{"items": out})
}

func (h handlers) get(c fiber.Ctx) error {
	id := c.Params("uuid")
	if _, err := uuid.Parse(id); err != nil {
		return txhttp.NotFound(c)
	}
	r, err := h.svc.Get(c.Context(), id)
	switch {
	case err == nil:
		return c.JSON(toJSON(r))
	case errors.Is(err, ErrNotFound):
		return txhttp.NotFound(c)
	}
	return txhttp.Internal(c, h.log, err)
}

func (h handlers) versions(c fiber.Ctx) error {
	day, err := ParseDay(c.Params("date"))
	if err != nil {
		return badRequest(c, "date must be YYYY-MM-DD")
	}
	rows, err := h.svc.Versions(c.Context(), day)
	if err != nil {
		return txhttp.Internal(c, h.log, err)
	}
	out := make([]reportJSON, 0, len(rows))
	for _, r := range rows {
		out = append(out, toJSON(r))
	}
	return c.JSON(fiber.Map{"items": out})
}
