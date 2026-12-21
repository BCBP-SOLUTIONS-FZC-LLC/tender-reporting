package port

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestJobOutcomesAreSuccessAndFailure(t *testing.T) {
	assert.Equal(t, "success", JobSuccess)
	assert.Equal(t, "failure", JobFailure)
}

func TestNopMetricsRecordsNothingAndDoesNotPanic(t *testing.T) {
	var m Metrics = NopMetrics{}

	assert.NotPanics(t, func() {
		m.SecurityEvent("tenancy_violation")
		m.CatalogCodeMissing("TENDER_BD")
		m.EventDropped("cutoff")
		m.EventApplyLag("tender", time.Second)
		m.RebuildDuration(time.Second)
		m.RebuildFailed()
		m.OldestSeedingAge(time.Minute)
		m.DependencyRequest("tender-acl", "batch_check", "success", time.Second)
		m.JobRun("inbox-prune", JobRun{Outcome: JobSuccess})
	})
}
