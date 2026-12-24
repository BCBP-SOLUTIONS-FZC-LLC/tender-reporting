package metrics

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

func TestMain(m *testing.M) {
	_ = gincommon.ObservabilityMiddlewares(gincommon.Config{ServiceName: "tender-reporting", Domain: "tender_management", Environment: "dev"})
	os.Exit(m.Run())
}

func TestPlatformEventsAndTheServiceShareTheDependencyHistogramInEitherOrder(t *testing.T) {
	t.Setenv("AWS_ACCESS_KEY_ID", "test")
	t.Setenv("AWS_SECRET_ACCESS_KEY", "test")
	initEvents := func(t *testing.T, reg *prometheus.Registry) {
		warnings, err := events.InitMetrics(events.MetricsIdentityFromLabels(gincommon.MetricsConstLabels()), reg)
		require.NoError(t, err)
		assert.Empty(t, warnings, "platform-events had a registration refused")
	}

	for name, eventsFirst := range map[string]bool{"platform-events first": true, "service first": false} {
		t.Run(name, func(t *testing.T) {
			reg := prometheus.NewRegistry()
			if eventsFirst {
				initEvents(t, reg)
			}
			m, err := New(reg)
			require.NoError(t, err)
			if !eventsFirst {
				initEvents(t, reg)
			}

			m.DependencyRequest("catalog", "departments", "success", time.Millisecond)
			// A cancelled call is recorded by platform-events and reaches no network.
			queues, err := events.NewQueueInspector(events.QueueInspectorConfig{Region: "eu-west-1", EndpointURL: "http://127.0.0.1:1"})
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			_, err = queues.Stats(ctx, "http://127.0.0.1:1/000000000000/q")
			require.Error(t, err)

			families, err := reg.Gather()
			require.NoError(t, err)
			bounds := map[string][]float64{}
			for _, f := range families {
				if f.GetName() != "platform_dependency_request_seconds" {
					continue
				}
				for _, series := range f.GetMetric() {
					for _, l := range series.GetLabel() {
						if l.GetName() != "dependency" {
							continue
						}
						for _, b := range series.GetHistogram().GetBucket() {
							bounds[l.GetValue()] = append(bounds[l.GetValue()], b.GetUpperBound())
						}
					}
				}
			}
			preset := []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30}
			assert.Equal(t, map[string][]float64{"catalog": preset, "sqs": preset}, bounds)
		})
	}
}

func TestTheCountersOfFixedNamesStartAtZero(t *testing.T) {
	reg := prometheus.NewRegistry()

	// increase() over a series that first appears at 1 is 0, so without these the first event would never alert.
	_, err := New(reg)
	require.NoError(t, err)

	families, err := reg.Gather()
	require.NoError(t, err)
	got := map[string]float64{}
	for _, f := range families {
		for _, m := range f.GetMetric() {
			key := f.GetName()
			for _, l := range m.GetLabel() {
				if l.GetName() == "event" {
					key += " " + l.GetValue()
				}
			}
			if m.GetCounter() != nil {
				got[key] = m.GetCounter().GetValue()
			}
		}
	}
	const p = "tender_management_tender_reporting_"
	assert.Equal(t, map[string]float64{
		p + "security_events_total tenancy_violation":   0,
		p + "security_events_total caller_not_admitted": 0,
		p + "rebuild_failures_total":                    0,
	}, got)
}

func TestMetricsAreRegisteredAndRecordedUnderTheServicePrefix(t *testing.T) {
	reg := prometheus.NewRegistry()
	m, err := New(reg)
	require.NoError(t, err)

	m.SecurityEvent("tenancy_violation")
	m.SecurityEvent("tenancy_violation")
	m.CatalogCodeMissing("TENDER_BD")
	m.EventDropped("cutoff")
	m.EventApplyLag("tender", 3*time.Second)
	m.RebuildDuration(90 * time.Second)
	m.RebuildFailed()
	m.OldestSeedingAge(2 * time.Minute)
	m.OldestSeedingAge(time.Minute)
	m.DependencyRequest("tender-acl", "batch_check", "error", 40*time.Millisecond)
	at := time.Unix(1_800_000_000, 0)
	m.JobRun("inbox-prune", port.JobRun{Outcome: port.JobSuccess, Items: map[string]int{"deleted": 2}, At: at, Interval: time.Hour, StaleAfter: 3 * time.Hour})

	assert.InDelta(t, 2, testutil.ToFloat64(m.securityEvents.WithLabelValues("tenancy_violation")), 0)
	assert.InDelta(t, 1, testutil.ToFloat64(m.catalogMissing.WithLabelValues("TENDER_BD")), 0)
	assert.InDelta(t, 1, testutil.ToFloat64(m.eventsDropped.WithLabelValues("cutoff")), 0)
	assert.Equal(t, 1, testutil.CollectAndCount(m.eventLag))
	assert.Equal(t, 1, testutil.CollectAndCount(m.rebuildDuration))
	assert.Equal(t, 1, testutil.CollectAndCount(m.dependency), "the platform's shared histogram, by dependency, operation and outcome")
	assert.InDelta(t, 1, testutil.ToFloat64(m.rebuildFailures), 0)
	assert.InDelta(t, 60, testutil.ToFloat64(m.oldestSeeding), 0, "a sample sets the gauge, not adds to it")
	assert.InDelta(t, 2, testutil.ToFloat64(m.jobItems.WithLabelValues("deleted")), 0)
	assert.InDelta(t, float64(at.Unix()), testutil.ToFloat64(m.lastSuccess.WithLabelValues()), 0)
	assert.InDelta(t, 3600, testutil.ToFloat64(m.interval.WithLabelValues()), 0)
	assert.InDelta(t, 10800, testutil.ToFloat64(m.staleAfter.WithLabelValues()), 0)

	families, err := reg.Gather()
	require.NoError(t, err)
	index := map[string]int{}
	for i, f := range families {
		assert.Regexp(t, `^(tender_management_tender_reporting_[a-z_]+|platform_dependency_request_seconds)$`, f.GetName())
		index[f.GetName()] = i
	}

	const p = "tender_management_tender_reporting_"
	want := []struct {
		name    string
		kind    string
		labels  []string
		buckets []float64
	}{
		{p + "security_events_total", "COUNTER", []string{"event"}, nil},
		{p + "catalog_code_missing_total", "COUNTER", []string{"code"}, nil},
		{p + "events_dropped_total", "COUNTER", []string{"reason"}, nil},
		{p + "rebuild_failures_total", "COUNTER", nil, nil},
		{p + "event_apply_lag_seconds", "HISTOGRAM", []string{"stream"}, []float64{0.1, 0.5, 1, 5, 15, 30, 60, 120, 300, 900}},
		{p + "rebuild_duration_seconds", "HISTOGRAM", nil, []float64{1, 5, 15, 30, 60, 120, 300, 600, 1800, 3600}},
		{p + "oldest_seeding_age_seconds", "GAUGE", nil, nil},
		{p + "job_last_success_timestamp_seconds", "GAUGE", nil, nil},
		{p + "job_interval_seconds", "GAUGE", nil, nil},
		{p + "job_stale_after_seconds", "GAUGE", nil, nil},
		{p + "job_items_total", "COUNTER", []string{"result"}, nil},
	}
	constLabels := gincommon.MetricsConstLabels()
	for _, w := range want {
		i, ok := index[w.name]
		require.True(t, ok, w.name)
		f := families[i]
		assert.Equal(t, w.kind, f.GetType().String(), w.name)
		series := 1
		if w.name == p+"security_events_total" {
			series = 2 // both events exist from the start
		}
		require.Len(t, f.GetMetric(), series, w.name)
		var labels []string
		for _, l := range f.GetMetric()[0].GetLabel() {
			if _, isConst := constLabels[l.GetName()]; !isConst {
				labels = append(labels, l.GetName())
			}
		}
		assert.ElementsMatch(t, w.labels, labels, w.name)
		if w.buckets != nil {
			var bounds []float64
			for _, b := range f.GetMetric()[0].GetHistogram().GetBucket() {
				bounds = append(bounds, b.GetUpperBound())
			}
			assert.Equal(t, w.buckets, bounds, w.name)
		}
	}

	lag := families[index[p+"event_apply_lag_seconds"]].GetMetric()[0]
	var stream string
	for _, l := range lag.GetLabel() {
		if l.GetName() == "stream" {
			stream = l.GetValue()
		}
	}
	assert.Equal(t, "tender", stream)
	assert.InDelta(t, 3, lag.GetHistogram().GetSampleSum(), 0, "the lag is observed in seconds")
	assert.EqualValues(t, 1, lag.GetHistogram().GetSampleCount())
	rebuild := families[index[p+"rebuild_duration_seconds"]].GetMetric()[0].GetHistogram()
	assert.InDelta(t, 90, rebuild.GetSampleSum(), 0, "the rebuild duration is observed in seconds")
	assert.EqualValues(t, 1, rebuild.GetSampleCount())
}

func TestFailedJobRunLeavesTheLastSuccessUnset(t *testing.T) {
	m, err := New(prometheus.NewRegistry())
	require.NoError(t, err)

	m.JobRun("inbox-prune", port.JobRun{Outcome: port.JobFailure, At: time.Now()})

	assert.Zero(t, testutil.CollectAndCount(m.lastSuccess), "no success series exists until a run succeeds")
	assert.Zero(t, testutil.CollectAndCount(m.interval))
}

func TestOnlyASuccessfulRunAdvancesTheLastSuccess(t *testing.T) {
	m, err := New(prometheus.NewRegistry())
	require.NoError(t, err)
	first, later := time.Unix(1_800_000_000, 0), time.Unix(1_800_003_600, 0)

	m.JobRun("inbox-prune", port.JobRun{Outcome: port.JobSuccess, At: first})
	m.JobRun("inbox-prune", port.JobRun{Outcome: port.JobFailure, At: later})

	assert.InDelta(t, float64(first.Unix()), testutil.ToFloat64(m.lastSuccess.WithLabelValues()), 0)

	m.JobRun("inbox-prune", port.JobRun{Outcome: port.JobSuccess, At: later})

	assert.InDelta(t, float64(later.Unix()), testutil.ToFloat64(m.lastSuccess.WithLabelValues()), 0)
}

func TestBuildingTheMetricsTwiceSharesOneSet(t *testing.T) {
	reg := prometheus.NewRegistry()
	first, err := New(reg)
	require.NoError(t, err)
	second, err := New(reg)
	require.NoError(t, err)

	first.SecurityEvent("tenancy_violation")

	assert.InDelta(t, 1, testutil.ToFloat64(second.securityEvents.WithLabelValues("tenancy_violation")), 0)
}

func TestNewOnARegistryHoldingAServiceMetricNameOfAnotherTypeNamesTheClashAndBuildsTheRest(t *testing.T) {
	const clash = "tender_management_tender_reporting_events_dropped_total"
	reg := prometheus.NewRegistry()
	require.NoError(t, reg.Register(prometheus.NewGauge(prometheus.GaugeOpts{Name: clash, Help: "another collector"})))

	m, err := New(reg)

	require.Error(t, err)
	assert.ErrorContains(t, err, clash)
	require.NotNil(t, m)
	m.CatalogCodeMissing("CONTRACTS")
	assert.InDelta(t, 1, testutil.ToFloat64(m.catalogMissing.WithLabelValues("CONTRACTS")), 0)
}

func TestPushGroupsByCronJobWithPostSemantics(t *testing.T) {
	var method, path, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, path = r.Method, r.URL.Path
		b, _ := io.ReadAll(r.Body)
		body = string(b)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	reg := prometheus.NewRegistry()
	m, err := New(reg)
	require.NoError(t, err)
	m.JobRun("inbox-prune", port.JobRun{Outcome: port.JobSuccess, At: time.Now(), Interval: 24 * time.Hour, StaleAfter: 48 * time.Hour})

	require.NoError(t, Push(context.Background(), srv.URL, "inbox-prune", reg))

	assert.Equal(t, http.MethodPost, method, "POST keeps the series a failed run leaves unset")
	assert.Equal(t, "/metrics/job/tender-reporting-jobs/cronjob/inbox-prune", path)
	assert.NotEmpty(t, body)
}

func TestPushWithNoPushgatewayDoesNothing(t *testing.T) {
	require.NoError(t, Push(context.Background(), "", "inbox-prune", prometheus.NewRegistry()))
}
