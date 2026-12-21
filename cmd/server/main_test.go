package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/cmd/internal/boot"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/config"
)

func apiEnv(databaseFile string) map[string]string {
	return map[string]string{
		"APP_ENV":                     "dev",
		"OTEL_EXPORTER_OTLP_ENDPOINT": "http://127.0.0.1:1",
		"DATABASE_URL_FILE":           databaseFile,
		"ENGINE_BASE_URL":             "http://127.0.0.1:1",
		"TENDER_ACL_BASE_URL":         "http://127.0.0.1:1",
		"CATALOG_BASE_URL":            "http://127.0.0.1:1",
		"CALLER_GATEWAY":              "gateway",
		"CALLER_OPERATOR":             "ops/operator",
		"CALLER_METRICS_SCRAPER":      "monitoring/scraper",
	}
}

// briefFlush shortens the tracer's export timeout: the collector at 127.0.0.1:1 never answers.
func briefFlush(t *testing.T) {
	t.Helper()
	t.Setenv("OTEL_EXPORTER_OTLP_TIMEOUT", "100")
}

func TestRunRefusesAnIncompleteConfiguration(t *testing.T) {
	var stderr bytes.Buffer

	code := run(config.MapSource(map[string]string{}), &stderr, make(chan struct{}))

	assert.Equal(t, 1, code)
	assert.Contains(t, stderr.String(), "DATABASE_URL_FILE")
}

func TestRunStopsWhenThePoolCannotBeOpened(t *testing.T) {
	briefFlush(t)

	code := run(config.MapSource(apiEnv("/nonexistent/app")), &bytes.Buffer{}, make(chan struct{}))

	assert.Equal(t, 1, code, "an unreadable database secret stops the start")
}

func TestBuildNamesTheFailedPool(t *testing.T) {
	briefFlush(t)
	cfg, log, ok := boot.Start(config.API, config.MapSource(apiEnv("/nonexistent/app")), &bytes.Buffer{})
	require.True(t, ok)

	_, err := build(context.Background(), cfg, log)

	assert.ErrorContains(t, err, "app pool")
}

func TestBuildRefusesAPoolThatCannotConnect(t *testing.T) {
	briefFlush(t)
	file := filepath.Join(t.TempDir(), "url")
	require.NoError(t, os.WriteFile(file, []byte("postgres://tr_app@127.0.0.1:1/tender_reporting?sslmode=disable&connect_timeout=1"), 0o600))
	cfg, log, ok := boot.Start(config.API, config.MapSource(apiEnv(file)), &bytes.Buffer{})
	require.True(t, ok)

	_, err := build(context.Background(), cfg, log)

	assert.ErrorContains(t, err, "app pool")
}
