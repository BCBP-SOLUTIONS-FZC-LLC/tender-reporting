package port

import "time"

// Metrics records the service metrics of LLD §7.4 item 2.
type Metrics interface {
	// SecurityEvent counts a security event by its fixed name, such as tenancy_violation.
	SecurityEvent(event string)
	// CatalogCodeMissing counts a department code the Catalog no longer knows.
	CatalogCodeMissing(code string)
	// EventDropped counts an event dropped for a reason: cutoff, deleted_tenant, unknown_type or not_tender.
	EventDropped(reason string)
	// EventApplyLag records the seconds from an event's envelope time to its application, by stream.
	EventApplyLag(stream string, lag time.Duration)
	// RebuildDuration records the time one rebuild took.
	RebuildDuration(d time.Duration)
	// RebuildFailed counts a rebuild that gave up.
	RebuildFailed()
	// OldestSeedingAge sets the age of the oldest tenant still seeding.
	OldestSeedingAge(d time.Duration)
	// JobRun records one CronJob run under name.
	JobRun(name string, r JobRun)
	// DependencyRequest records the wall time of one call to a peer, by dependency name, operation and outcome
	// (success or error), as platform_dependency_request_seconds (LLD §7.4 item 2).
	DependencyRequest(dependency, operation, outcome string, d time.Duration)
}

type JobRun struct {
	Outcome  string
	Items    map[string]int
	Duration time.Duration
	At       time.Time
	// Interval and StaleAfter are the job's schedule interval and staleness threshold (LLD §7.1 item 1).
	Interval   time.Duration
	StaleAfter time.Duration
}

const (
	JobSuccess = "success"
	JobFailure = "failure"
)

// NopMetrics records nothing.
type NopMetrics struct{}

var _ Metrics = NopMetrics{}

func (NopMetrics) SecurityEvent(string)                {}
func (NopMetrics) CatalogCodeMissing(string)           {}
func (NopMetrics) EventDropped(string)                 {}
func (NopMetrics) EventApplyLag(string, time.Duration) {}
func (NopMetrics) RebuildDuration(time.Duration)       {}
func (NopMetrics) RebuildFailed()                      {}
func (NopMetrics) OldestSeedingAge(time.Duration)      {}
func (NopMetrics) JobRun(string, JobRun)               {}

func (NopMetrics) DependencyRequest(string, string, string, time.Duration) {}
