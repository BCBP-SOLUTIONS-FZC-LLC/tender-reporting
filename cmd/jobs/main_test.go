package main

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/config"
)

func jobsEnv(t *testing.T) map[string]string {
	t.Helper()
	t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "100")
	return map[string]string{
		"APP_ENV":                     "dev",
		"OTEL_EXPORTER_OTLP_ENDPOINT": "http://127.0.0.1:1",
		"WORKER_DATABASE_URL_FILE":    "/nonexistent/worker",
	}
}

func TestRunRefusesAMissingOrUnknownJob(t *testing.T) {
	var stderr bytes.Buffer
	src := config.MapSource(jobsEnv(t))

	assert.Equal(t, exitUsage, run(nil, src, &stderr))
	assert.Equal(t, exitUsage, run([]string{"nope"}, src, &stderr))
	assert.Equal(t, exitUsage, run([]string{"inbox-prune", "extra"}, src, &stderr))
	assert.Contains(t, stderr.String(), "inbox-prune")
}

func TestRunRefusesAnIncompleteConfiguration(t *testing.T) {
	var stderr bytes.Buffer

	code := run([]string{"inbox-prune"}, config.MapSource(map[string]string{}), &stderr)

	assert.Equal(t, exitFailed, code)
	assert.Contains(t, stderr.String(), "WORKER_DATABASE_URL_FILE")
}

func TestARunThatCannotOpenItsPoolFails(t *testing.T) {
	assert.Equal(t, exitFailed, run([]string{"inbox-prune"}, config.MapSource(jobsEnv(t)), &bytes.Buffer{}))
}

func TestAFailedRunStillPushesItsMetrics(t *testing.T) {
	env := jobsEnv(t)
	env["PROMETHEUS_PUSHGATEWAY_URL"] = "http://127.0.0.1:1"

	assert.Equal(t, exitFailed, run([]string{"inbox-prune"}, config.MapSource(env), &bytes.Buffer{}))
}
