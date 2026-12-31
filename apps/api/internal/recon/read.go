package recon

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/db"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/recon/recondb"
)

// ErrNotFound is a report the tenant does not have. A report of another tenant looks the same.
var ErrNotFound = errors.New("recon: report not found")

// Read limits.
const (
	DefaultListLimit = 31
	MaxListLimit     = 100
)

// Report is a stored report as the tenant reads it.
type Report struct {
	UUID         string
	BusinessDate string
	Version      int
	// IsCurrent is true for the highest version of the day.
	IsCurrent    bool
	Status       string
	GatewayCheck string
	VendorCheck  string
	Provider     string
	FailureCode  string
	WindowStart  time.Time
	WindowEnd    time.Time
	GeneratedAt  time.Time
	Summary      Summary
	// Findings is filled by Get only.
	Findings []StoredFinding
}

// StoredFinding is a finding as the tenant reads it.
type StoredFinding struct {
	UUID                                       string
	Type, Severity                             string
	Provider, ProviderPaymentID                string
	PurchaseUUID, PaymentUUID, TransactionUUID string
	Metal                                      string
	ExpectedPaise, ActualPaise                 *int64
	ExpectedMg, ActualMg                       *int64
}

func fromRow(r recondb.ReconReport) Report {
	out := Report{UUID: r.Uuid, BusinessDate: r.BusinessDate.Format("2006-01-02"), Version: int(r.Version), Status: r.Status,
		GatewayCheck: r.GatewayCheck, VendorCheck: r.VendorCheck, WindowStart: r.WindowStart, WindowEnd: r.WindowEnd, GeneratedAt: r.GeneratedAt,
		Summary: Summary{GatewayPayments: int(r.GatewayPayments), RecordedPayments: int(r.RecordedPayments), LedgerCredits: int(r.LedgerCredits),
			GatewayCapturedPaise: r.GatewayCapturedPaise, LedgerCreditedPaise: r.LedgerCreditedPaise, GoldMg: r.LedgerCreditedGoldMg,
			SilverMg: r.LedgerCreditedSilverMg, Findings: int(r.FindingCount), Critical: int(r.CriticalCount)}}
	if r.Provider != nil {
		out.Provider = *r.Provider
	}
	if r.FailureCode != nil {
		out.FailureCode = *r.FailureCode
	}
	return out
}

func sv(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// List returns the current report of each business day in [from, to], newest day first, for the tenant in ctx.
func (s *Service) List(ctx context.Context, from, to Day, limit int) ([]Report, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	if limit <= 0 {
		limit = DefaultListLimit
	}
	limit = min(limit, MaxListLimit)
	var out []Report
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := recondb.New(tx).ListReports(ctx, recondb.ListReportsParams{TenantID: tenantID, FromDate: from.Time(), ToDate: to.Time(), MaxRows: int32(limit)})
		for _, r := range rows {
			rep := fromRow(r)
			rep.IsCurrent = true
			out = append(out, rep)
		}
		return err
	})
	return out, err
}

// Versions returns every version of one business day, newest first.
func (s *Service) Versions(ctx context.Context, day Day) ([]Report, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return nil, db.ErrNoTenant
	}
	var out []Report
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := recondb.New(tx).ListReportVersions(ctx, recondb.ListReportVersionsParams{TenantID: tenantID, BusinessDate: day.Time()})
		for i, r := range rows {
			rep := fromRow(r)
			rep.IsCurrent = i == 0
			out = append(out, rep)
		}
		return err
	})
	return out, err
}

// Get returns one report with its findings. A uuid of another tenant is ErrNotFound.
func (s *Service) Get(ctx context.Context, uuid string) (Report, error) {
	tenantID, ok := db.TenantID(ctx)
	if !ok {
		return Report{}, db.ErrNoTenant
	}
	var out Report
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		q := recondb.New(tx)
		r, err := q.GetReport(ctx, recondb.GetReportParams{TenantID: tenantID, Uuid: uuid})
		if err != nil {
			return err
		}
		out = fromRow(recondb.ReconReport{ID: r.ID, Uuid: r.Uuid, TenantID: r.TenantID, BusinessDate: r.BusinessDate, Version: r.Version,
			Status: r.Status, GatewayCheck: r.GatewayCheck, VendorCheck: r.VendorCheck, Provider: r.Provider, WindowStart: r.WindowStart,
			WindowEnd: r.WindowEnd, GatewayPayments: r.GatewayPayments, RecordedPayments: r.RecordedPayments, LedgerCredits: r.LedgerCredits,
			GatewayCapturedPaise: r.GatewayCapturedPaise, LedgerCreditedPaise: r.LedgerCreditedPaise, LedgerCreditedGoldMg: r.LedgerCreditedGoldMg,
			LedgerCreditedSilverMg: r.LedgerCreditedSilverMg, FindingCount: r.FindingCount, CriticalCount: r.CriticalCount,
			FailureCode: r.FailureCode, Fingerprint: r.Fingerprint, GeneratedAt: r.GeneratedAt})
		out.IsCurrent = r.IsCurrent
		fs, err := q.ListFindings(ctx, recondb.ListFindingsParams{TenantID: tenantID, ReportID: r.ID})
		for _, f := range fs {
			sf := StoredFinding{UUID: f.Uuid, Type: f.FindingType, Severity: f.Severity, Provider: f.Provider, ProviderPaymentID: f.ProviderPaymentID,
				PurchaseUUID: sv(f.PurchaseUuid), PaymentUUID: sv(f.PaymentUuid), TransactionUUID: sv(f.TransactionUuid),
				ExpectedPaise: f.ExpectedPaise, ActualPaise: f.ActualPaise, ExpectedMg: f.ExpectedMg, ActualMg: f.ActualMg}
			if f.Metal.Valid {
				sf.Metal = string(f.Metal.MetalT)
			}
			out.Findings = append(out.Findings, sf)
		}
		return err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return Report{}, ErrNotFound
	}
	return out, err
}
