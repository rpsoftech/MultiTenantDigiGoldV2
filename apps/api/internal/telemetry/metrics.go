package telemetry

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

// Metric names. docs/monitoring.md has the alert examples.
const (
	MetricCriticalErrors  = "digigold.errors.critical"
	MetricPaymentRefunds  = "digigold.payment.refunds"
	MetricOutboxBacklog   = "digigold.outbox.backlog"
	MetricOutboxOldestAge = "digigold.outbox.oldest_age"
)

// Refund outcomes.
const (
	RefundDone   = "refunded"
	RefundFailed = "failed"
)

type instruments struct{ critical, refunds metric.Int64Counter }

// counters is empty while telemetry is off, so counting costs nothing then.
var counters atomic.Pointer[instruments]

// startCounters builds the counters and reports every series at zero, so an alert on an increase also sees the
// first one.
func startCounters(ctx context.Context, m metric.Meter) error {
	critical, err := m.Int64Counter(MetricCriticalErrors, metric.WithDescription("Log lines that need a person: ALERT lines and panics"))
	if err != nil {
		return err
	}
	refunds, err := m.Int64Counter(MetricPaymentRefunds, metric.WithDescription("Payment refunds recorded, by outcome"))
	if err != nil {
		return err
	}
	critical.Add(ctx, 0)
	for _, outcome := range []string{RefundDone, RefundFailed} {
		refunds.Add(ctx, 0, metric.WithAttributes(attribute.String("outcome", outcome)))
	}
	counters.Store(&instruments{critical, refunds})
	return nil
}

// PaymentRefund counts one refund that was recorded. Call it after the transaction committed.
func PaymentRefund(ctx context.Context, outcome string) {
	if i := counters.Load(); i != nil {
		i.refunds.Add(context.WithoutCancel(ctx), 1, metric.WithAttributes(attribute.String("outcome", outcome)))
	}
}

// ObserveOutbox reports the open events of the outbox and the age of the oldest one. read runs at every metric
// export, and only then. When it fails the two outbox metrics are left out of that export and the rest is still sent.
func (t *Telemetry) ObserveOutbox(read func(ctx context.Context) (open int64, oldestSeconds float64, err error)) error {
	if t == nil {
		return nil
	}
	m := t.metrics.Meter(scope)
	open, err := m.Int64ObservableGauge(MetricOutboxBacklog, metric.WithDescription("Events that are due and neither processed nor failed"))
	if err != nil {
		return err
	}
	age, err := m.Float64ObservableGauge(MetricOutboxOldestAge, metric.WithUnit("s"),
		metric.WithDescription("How long the longest waiting event has been due"))
	if err != nil {
		return err
	}
	_, err = m.RegisterCallback(func(ctx context.Context, o metric.Observer) error {
		n, secs, err := read(ctx)
		if err != nil {
			// An error returned here would drop the whole export, the critical errors with it.
			t.log.Warn("telemetry could not read the outbox backlog", "error", err)
			return nil
		}
		o.ObserveInt64(open, n)
		o.ObserveFloat64(age, secs)
		return nil
	}, open, age)
	return err
}

// Logger returns log with its critical lines counted. It returns log itself when telemetry is off.
func (t *Telemetry) Logger(log *slog.Logger) *slog.Logger {
	if t == nil {
		return log
	}
	return slog.New(countingHandler{log.Handler()})
}

// critical says whether a log line is one that needs a person. The code marks those with "ALERT " (see
// docs/monitoring.md); a panic in a request is one too.
func critical(r slog.Record) bool {
	return r.Level >= slog.LevelError && (r.Message == "panic" || strings.HasPrefix(r.Message, "ALERT "))
}

type countingHandler struct{ slog.Handler }

func (h countingHandler) Handle(ctx context.Context, r slog.Record) error {
	if i := counters.Load(); i != nil && critical(r) {
		i.critical.Add(context.WithoutCancel(ctx), 1)
	}
	return h.Handler.Handle(ctx, r)
}

func (h countingHandler) WithAttrs(a []slog.Attr) slog.Handler {
	return countingHandler{h.Handler.WithAttrs(a)}
}

func (h countingHandler) WithGroup(name string) slog.Handler {
	return countingHandler{h.Handler.WithGroup(name)}
}
