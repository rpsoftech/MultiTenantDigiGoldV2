package sip

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/auth"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/httpx"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/sip/sipdb"
	"github.com/rpsoftech/multitenantdigigoldv2/apps/api/internal/txhttp"
)

// Page sizes of the monitor.
const (
	DefaultMonitorPage = 50
	MaxMonitorPage     = 200
)

// outcomeUpcoming counts the debits of a day that are not planned yet. It is not a stored outcome.
const outcomeUpcoming = "upcoming"

// ErrBadCursor means before names no plan of the shop.
var ErrBadCursor = errors.New("sip: unknown cursor")

// Monitored is one plan as the shop sees it.
type Monitored struct {
	UUID          string     `json:"uuid"`
	CustomerUUID  string     `json:"customer_uuid"`
	CustomerName  string     `json:"customer_name"`
	CustomerPhone string     `json:"customer_phone"`
	Metal         string     `json:"metal"`
	AmountPaise   int64      `json:"amount_paise"`
	Frequency     string     `json:"frequency"`
	RunTime       string     `json:"run_time"`
	DayOfWeek     int        `json:"day_of_week,omitempty"`
	DayOfMonth    int        `json:"day_of_month,omitempty"`
	Status        string     `json:"status"`
	FailureCount  int        `json:"failure_count"`
	NextRunAt     *time.Time `json:"next_run_at,omitempty"`
	LastOutcome   string     `json:"last_outcome,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

// DayOutcome is the debits of one day with one outcome.
type DayOutcome struct {
	Outcome     string `json:"outcome"`
	Count       int64  `json:"count"`
	AmountPaise int64  `json:"amount_paise"`
}

// Day is the debits of one IST day.
type Day struct {
	Date        string       `json:"date"`
	Count       int64        `json:"count"`
	AmountPaise int64        `json:"amount_paise"`
	ByOutcome   []DayOutcome `json:"by_outcome"`
}

// Summary is today's and tomorrow's debits.
type Summary struct {
	Today    Day `json:"today"`
	Tomorrow Day `json:"tomorrow"`
}

// Monitor lists the shop's plans, newest first. status is empty or a plan status, failing keeps only plans with
// failed debits, before is empty or the uuid of the last plan of the page above. p decides how phone numbers read.
func (s *Service) Monitor(ctx context.Context, p auth.Principal, status string, failing bool, before string, limit int) (out []Monitored, more bool, err error) {
	if limit <= 0 {
		limit = DefaultMonitorPage
	}
	limit = min(limit, MaxMonitorPage)
	out = []Monitored{}
	err = s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		// A cursor that is no plan of this shop would read as the end of the list.
		if before != "" {
			found, err := sipdb.New(tx).SIPExists(ctx, before)
			if err != nil {
				return fmt.Errorf("sip: monitor cursor: %w", err)
			}
			if !found {
				return ErrBadCursor
			}
		}
		rows, err := sipdb.New(tx).AdminListSIPs(ctx, sipdb.AdminListSIPsParams{
			Status: status, Failing: failing, BeforeUuid: before, MaxRows: int32(limit + 1)})
		if err != nil {
			return fmt.Errorf("sip: monitor: %w", err)
		}
		if len(rows) > limit {
			rows, more = rows[:limit], true
		}
		for _, r := range rows {
			m := Monitored{UUID: r.Uuid, CustomerUUID: r.CustomerUuid, CustomerName: r.CustomerName, CustomerPhone: auth.PhoneFor(p, r.CustomerPhone),
				Metal: r.Metal, AmountPaise: r.AmountPaise, Frequency: r.Frequency, RunTime: r.RunTime,
				DayOfWeek: int(r.DayOfWeek), DayOfMonth: int(r.DayOfMonth), Status: r.Status, FailureCount: int(r.FailureCount),
				LastOutcome: r.LastOutcome, CreatedAt: r.CreatedAt}
			if r.Status == StatusActive {
				m.NextRunAt = r.NextRunAt
			}
			out = append(out, m)
		}
		return nil
	})
	return out, more, err
}

// DaySummary counts the debits of today and tomorrow in India: the runs already planned for the day, whatever
// became of them, and the active plans whose schedule still falls on it. A holiday the market announces later is
// not known here.
func (s *Service) DaySummary(ctx context.Context) (Summary, error) {
	now := s.now().In(IST)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, IST)
	var out Summary
	err := s.DB.WithTenantTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		if out.Today, err = daySummary(ctx, sipdb.New(tx), today); err != nil {
			return err
		}
		out.Tomorrow, err = daySummary(ctx, sipdb.New(tx), today.AddDate(0, 0, 1))
		return err
	})
	return out, err
}

func daySummary(ctx context.Context, q *sipdb.Queries, day time.Time) (Day, error) {
	end := day.AddDate(0, 0, 1)
	out := Day{Date: day.Format(time.DateOnly), ByOutcome: []DayOutcome{}}
	add := func(d DayOutcome) {
		out.Count += d.Count
		out.AmountPaise += d.AmountPaise
		out.ByOutcome = append(out.ByOutcome, d)
	}
	runs, err := q.RunTotalsBetween(ctx, sipdb.RunTotalsBetweenParams{Since: day, Until: end})
	if err != nil {
		return Day{}, fmt.Errorf("sip: day runs: %w", err)
	}
	for _, r := range runs {
		add(DayOutcome{Outcome: r.Outcome, Count: r.Runs, AmountPaise: r.AmountPaise})
	}
	groups, err := q.ActiveScheduleTotals(ctx, end)
	if err != nil {
		return Day{}, fmt.Errorf("sip: day schedules: %w", err)
	}
	upcoming := DayOutcome{Outcome: outcomeUpcoming}
	for _, g := range groups {
		next, err := NextRun(Schedule{Frequency: g.Frequency, RunTime: g.RunTime, DayOfWeek: int(g.DayOfWeek), DayOfMonth: int(g.DayOfMonth)},
			day.Add(-time.Nanosecond))
		if err != nil {
			return Day{}, fmt.Errorf("sip: day schedules: %w", err)
		}
		if next.Before(end) {
			upcoming.Count += g.Plans
			upcoming.AmountPaise += g.AmountPaise
		}
	}
	if upcoming.Count > 0 {
		add(upcoming)
	}
	return out, nil
}

func (h handlers) monitor(c fiber.Ctx) error {
	bad := func(msg string) error { return httpx.Error(c, fiber.StatusBadRequest, "bad_request", msg) }
	status := c.Query("status")
	switch status {
	case "", StatusActive, StatusPaused, StatusCancelled:
	default:
		return bad("status must be active, paused or cancelled")
	}
	failing := c.Query("failing")
	if failing != "" && failing != "true" && failing != "false" {
		return bad("failing must be true or false")
	}
	limit := 0
	if v := c.Query("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxMonitorPage {
			return bad("limit must be from 1 to 200")
		}
		limit = n
	}
	before := c.Query("before")
	if before != "" && !txhttp.ValidUUID(before) {
		return bad("before must be a plan uuid")
	}
	p, _ := auth.PrincipalFrom(c.Context())
	list, more, err := h.svc.Monitor(c.Context(), p, status, failing == "true", before, limit)
	if errors.Is(err, ErrBadCursor) {
		return bad("before must be a plan uuid of this shop")
	}
	if err != nil {
		return h.fail(c, err)
	}
	next := ""
	if more {
		next = list[len(list)-1].UUID
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.JSON(fiber.Map{"items": list, "next_before": next})
}

func (h handlers) summary(c fiber.Ctx) error {
	sum, err := h.svc.DaySummary(c.Context())
	if err != nil {
		return h.fail(c, err)
	}
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.JSON(sum)
}
