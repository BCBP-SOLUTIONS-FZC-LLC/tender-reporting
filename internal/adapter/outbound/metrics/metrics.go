// Package metrics registers the service metrics of LLD §7.4 item 2 through the platform HTTP library, which adds the
// identity labels and checks the names.
package metrics

import (
	"context"
	"errors"
	"time"

	events "github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/push"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

// LabelCronJob is the grouping label the Pushgateway adds to every series a CronJob pushes.
const LabelCronJob = "cronjob"

// rebuildBuckets and lagBuckets are in seconds: a rebuild runs for minutes, an event applies within a minute (LLD §7.4
// item 3).
var (
	rebuildBuckets = []float64{1, 5, 15, 30, 60, 120, 300, 600, 1800, 3600}
	lagBuckets     = []float64{0.1, 0.5, 1, 5, 15, 30, 60, 120, 300, 900}
)

type Metrics struct {
	securityEvents, catalogMissing, eventsDropped *gincommon.CounterVec
	rebuildFailures                               gincommon.Counter
	eventLag                                      *gincommon.HistogramVec
	rebuildDuration                               *gincommon.HistogramVec
	oldestSeeding                                 gincommon.Gauge
	dependency                                    *gincommon.HistogramVec
	jobItems                                      *gincommon.CounterVec
	lastSuccess, interval, staleAfter             *gincommon.GaugeVec
}

var _ port.Metrics = (*Metrics)(nil)

// New registers the metrics on reg (nil is the library's registerer). The job series carry no label of their own: the
// Pushgateway's grouping key adds cronjob to every pushed series.
func New(reg gincommon.Registerer) (*Metrics, error) {
	const prefix = "tender_management_tender_reporting_"
	m := &Metrics{}
	var errs []error
	add := func(err error) { errs = append(errs, err) }
	var err error
	m.securityEvents, err = reuse(gincommon.NewCounterVec(reg, prefix+"security_events_total", "Security events by name.", "event"))
	add(err)
	// increase() over a series that first appears at 1 is 0, so the events the pager watches exist from the start.
	if err == nil {
		for _, event := range []string{"tenancy_violation", "caller_not_admitted"} {
			m.securityEvents.WithLabelValues(event)
		}
	}
	m.catalogMissing, err = reuse(gincommon.NewCounterVec(reg, prefix+"catalog_code_missing_total", "Department codes the Catalog no longer knows.", "code"))
	add(err)
	m.eventsDropped, err = reuse(gincommon.NewCounterVec(reg, prefix+"events_dropped_total", "Events dropped, by reason.", "reason"))
	add(err)
	m.rebuildFailures, err = reuse(gincommon.NewCounter(reg, prefix+"rebuild_failures_total", "Rebuilds that gave up."))
	add(err)
	m.eventLag, err = reuse(gincommon.NewHistogramVec(reg, prefix+"event_apply_lag_seconds", "Seconds from an event's envelope time to its application.", lagBuckets, "stream"))
	add(err)
	m.rebuildDuration, err = reuse(gincommon.NewHistogramVec(reg, prefix+"rebuild_duration_seconds", "Seconds one rebuild took.", rebuildBuckets))
	add(err)
	m.oldestSeeding, err = reuse(gincommon.NewGauge(reg, prefix+"oldest_seeding_age_seconds", "Age of the oldest tenant still seeding."))
	add(err)
	m.dependency, err = dependencyHistogram(reg)
	add(err)
	m.lastSuccess, err = reuse(gincommon.NewGaugeVec(reg, prefix+"job_last_success_timestamp_seconds", "Time of the last run that finished every item."))
	add(err)
	m.interval, err = reuse(gincommon.NewGaugeVec(reg, prefix+"job_interval_seconds", "The CronJob's schedule interval."))
	add(err)
	m.staleAfter, err = reuse(gincommon.NewGaugeVec(reg, prefix+"job_stale_after_seconds", "The CronJob's staleness threshold."))
	add(err)
	m.jobItems, err = reuse(gincommon.NewCounterVec(reg, prefix+"job_items_total", "Items a CronJob run handled, by result.", "result"))
	add(err)
	return m, errors.Join(errs...)
}

func (m *Metrics) SecurityEvent(event string) { m.securityEvents.WithLabelValues(event).Inc() }

func (m *Metrics) CatalogCodeMissing(code string) { m.catalogMissing.WithLabelValues(code).Inc() }

func (m *Metrics) EventDropped(reason string) { m.eventsDropped.WithLabelValues(reason).Inc() }

func (m *Metrics) EventApplyLag(stream string, lag time.Duration) {
	m.eventLag.WithLabelValues(stream).Observe(lag.Seconds())
}

func (m *Metrics) RebuildDuration(d time.Duration) {
	m.rebuildDuration.WithLabelValues().Observe(d.Seconds())
}

func (m *Metrics) RebuildFailed() { m.rebuildFailures.Inc() }

func (m *Metrics) DependencyRequest(dependency, operation, outcome string, d time.Duration) {
	m.dependency.WithLabelValues(dependency, operation, outcome).Observe(d.Seconds())
}

func (m *Metrics) OldestSeedingAge(d time.Duration) { m.oldestSeeding.Set(d.Seconds()) }

// JobRun records one CronJob run; the series are pushed by Push.
func (m *Metrics) JobRun(_ string, r port.JobRun) {
	for result, n := range r.Items {
		m.jobItems.WithLabelValues(result).Add(float64(n))
	}
	if r.StaleAfter > 0 {
		m.staleAfter.WithLabelValues().Set(r.StaleAfter.Seconds())
	}
	if r.Interval > 0 {
		m.interval.WithLabelValues().Set(r.Interval.Seconds())
	}
	if r.Outcome == port.JobSuccess {
		m.lastSuccess.WithLabelValues().Set(float64(r.At.Unix()))
	}
}

const dependencyMetric = "platform_dependency_request_seconds"

var dependencyBuckets = []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// dependencyHistogram gives platform_dependency_request_seconds (LLD §7.4 item 2). The service starts platform-events
// first, which registers this histogram with its own help text for its SQS calls, and the help text of the
// platform-gincommon registry differs, so gincommon.NewSharedHistogramVec conflicts with it. A collector built with
// platform-events' help text is the same descriptor, so registering it hands back the one platform-events holds.
func dependencyHistogram(reg gincommon.Registerer) (*gincommon.HistogramVec, error) {
	if reg == nil {
		reg = gincommon.MetricsRegisterer()
	}
	var help string
	for _, e := range events.MetricsRegistry() {
		if e.Name == dependencyMetric {
			help = e.HelpText()
		}
	}
	// metric-guard: shared with platform-events
	h := prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name: dependencyMetric, Help: help, ConstLabels: gincommon.MetricsConstLabels(), Buckets: dependencyBuckets,
	}, []string{"dependency", "operation", "outcome"})
	return reuse(h, reg.Register(h))
}

// reuse takes the collector already registered under the same name, so building the metrics twice in one process, as a
// test does, shares one set.
func reuse[C any](c C, err error) (C, error) {
	var are prometheus.AlreadyRegisteredError
	if errors.As(err, &are) {
		if existing, ok := are.ExistingCollector.(C); ok {
			return existing, nil
		}
	}
	return c, err
}

// pushJob is the Pushgateway job name of every CronJob run.
const pushJob = "tender-reporting-jobs"

// Push sends the registry's series to the Pushgateway, grouped by cronjob. POST semantics keep the series a failed run
// does not set, so a last success survives it.
func Push(ctx context.Context, url, cronjob string, g gincommon.Gatherer) error {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return push.New(url, pushJob).Grouping(LabelCronJob, cronjob).Gatherer(g).AddContext(ctx)
}
