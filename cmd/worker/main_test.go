package main

import (
	"bytes"
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/cmd/internal/boot"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/config"
)

func workerEnv() map[string]string {
	return map[string]string{
		"APP_ENV":                     "dev",
		"OTEL_EXPORTER_OTLP_ENDPOINT": "http://127.0.0.1:1",
		"WORKER_DATABASE_URL_FILE":    "/nonexistent/worker",
		"TENDER_BASE_URL":             "http://127.0.0.1:1",
		"ENGINE_BASE_URL":             "http://127.0.0.1:1",
		"TENDER_QUEUE_URL":            "http://127.0.0.1:1/tender-reporting-q",
		"ENGINE_QUEUE_URL":            "http://127.0.0.1:1/wf-workflow-reporting-q",
		"AWS_REGION":                  "eu-west-1",
	}
}

func TestRunRefusesAnIncompleteConfiguration(t *testing.T) {
	var stderr bytes.Buffer

	code := run(config.MapSource(map[string]string{}), &stderr, make(chan struct{}))

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), "WORKER_DATABASE_URL_FILE")
}

func TestRunStopsWhenThePoolCannotBeOpened(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "100")

	code := run(config.MapSource(workerEnv()), &bytes.Buffer{}, make(chan struct{}))

	assert.Equal(t, 1, code, "an unreadable database secret stops the start")
}

func TestBuildNamesTheFailedPool(t *testing.T) {
	t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "100")
	cfg, log, ok := boot.Start(config.Worker, config.MapSource(workerEnv()), &bytes.Buffer{})
	require.True(t, ok)

	_, err := build(context.Background(), cfg, log)

	assert.ErrorContains(t, err, "worker pool")
}
