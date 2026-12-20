package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func apiEnv() map[string]string {
	return map[string]string{
		"APP_ENV": "dev", "OTEL_EXPORTER_OTLP_ENDPOINT": "otel:4317", "DATABASE_URL_FILE": "/secrets/api",
		"ENGINE_BASE_URL": "http://engine", "TENDER_ACL_BASE_URL": "http://acl", "CATALOG_BASE_URL": "http://catalog",
		"CALLER_GATEWAY": "gateway", "CALLER_OPERATOR": "ops/operator", "CALLER_METRICS_SCRAPER": "monitoring/prometheus",
	}
}

func workerEnv() map[string]string {
	return map[string]string{
		"APP_ENV": "prod", "OTEL_EXPORTER_OTLP_ENDPOINT": "otel:4317", "WORKER_DATABASE_URL_FILE": "/secrets/worker",
		"TENDER_BASE_URL": "http://tender", "ENGINE_BASE_URL": "http://engine", "TENDER_QUEUE_URL": "https://sqs/tender-reporting-q",
		"ENGINE_QUEUE_URL": "https://sqs/wf-workflow-reporting-q", "AWS_REGION": "eu-west-1",
	}
}

func TestLoadAPIAppliesTheDefaultsOfLLD81(t *testing.T) {
	cfg, err := Load(API, MapSource(apiEnv()))

	require.NoError(t, err)
	assert.Equal(t, 8080, cfg.Process.HTTPPort)
	assert.Equal(t, 9090, cfg.Process.MetricsPort)
	assert.Equal(t, 25*time.Second, cfg.Process.ShutdownGrace)
	assert.Equal(t, 120, cfg.Rebuild.LeaseSeconds)
	assert.Equal(t, 10*time.Second, cfg.Rebuild.Poll)
	assert.Equal(t, 5*time.Second, cfg.Rebuild.EnginePageTimeout)
	assert.Equal(t, 5*time.Second, cfg.Database.StatementTimeout)
	assert.Equal(t, 15*time.Second, cfg.Database.AnalyticsStatementTimeout)
	assert.Equal(t, "tender-app/tender-departure", cfg.Callers.TenderDeparture)
	assert.Equal(t, "gateway", cfg.Callers.Gateway)
	assert.Equal(t, "ops/operator", cfg.Callers.Operator)
	assert.Equal(t, "monitoring/prometheus", cfg.Callers.MetricsScraper)
	assert.Equal(t, "http://engine", cfg.Peers["ENGINE"].BaseURL)
	assert.Equal(t, 250*time.Millisecond, cfg.Peers["TENDER_ACL"].Timeout)
	assert.Equal(t, 2*time.Second, cfg.Peers["ENGINE"].Timeout)
	assert.Equal(t, 1.0, cfg.Process.TraceSampleRatio)
	assert.True(t, cfg.Process.IsDev())
	assert.True(t, cfg.Database.PGBouncerMode)
	assert.Equal(t, SecretFile("/secrets/api"), cfg.Database.URLFile)
}

func TestLoadWorkerReadsQueuesPeersAndTheRebuildSettings(t *testing.T) {
	env := workerEnv()
	env["REBUILD_LEASE_SECONDS"] = "60"
	env["REBUILD_POLL_SECONDS"] = "3"
	env["REBUILD_ENGINE_PAGE_TIMEOUT"] = "7s"
	env["SHUTDOWN_GRACE"] = "30"

	cfg, err := Load(Worker, MapSource(env))

	require.NoError(t, err)
	assert.Equal(t, 60, cfg.Rebuild.LeaseSeconds)
	assert.Equal(t, 3*time.Second, cfg.Rebuild.Poll)
	assert.Equal(t, 7*time.Second, cfg.Rebuild.EnginePageTimeout)
	assert.Equal(t, 30*time.Second, cfg.Process.ShutdownGrace)
	assert.Equal(t, "https://sqs/tender-reporting-q", cfg.Queues.TenderURL)
	assert.Equal(t, "https://sqs/wf-workflow-reporting-q", cfg.Queues.EngineURL)
	assert.Equal(t, "eu-west-1", cfg.Queues.Region)
	assert.Equal(t, "http://tender", cfg.Peers["TENDER"].BaseURL)
	assert.Equal(t, 5*time.Second, cfg.Peers["TENDER"].Timeout)
	assert.Equal(t, 0.1, cfg.Process.TraceSampleRatio)
	assert.Equal(t, SecretFile("/secrets/worker"), cfg.Database.WorkerURLFile)
}

func TestLoadJobsNeedsOnlyTheWorkerDatabaseAndTelemetry(t *testing.T) {
	cfg, err := Load(Jobs, MapSource(map[string]string{
		"APP_ENV": "prod", "OTEL_EXPORTER_OTLP_ENDPOINT": "otel:4317", "WORKER_DATABASE_URL_FILE": "/secrets/worker",
		"PROMETHEUS_PUSHGATEWAY_URL": "http://push", "JOB_INTERVAL_SECONDS": "86400", "JOB_STALE_AFTER_SECONDS": "129600",
	}))

	require.NoError(t, err)
	assert.Equal(t, 24*time.Hour, cfg.Process.JobInterval)
	assert.Equal(t, 36*time.Hour, cfg.Process.JobStaleAfter)
	assert.Equal(t, "http://push", cfg.Process.PushgatewayURL)
}

func TestLoadMigrateNeedsOnlyTheMigrationURLAndTheEnvironment(t *testing.T) {
	cfg, err := Load(Migrate, MapSource(map[string]string{"APP_ENV": "staging", "MIGRATION_DATABASE_URL_FILE": "/secrets/migrate"}))

	require.NoError(t, err)
	assert.Equal(t, SecretFile("/secrets/migrate"), cfg.Database.MigrationURLFile)
}

func TestLoadNamesEveryMissingVariableOfTheWorkload(t *testing.T) {
	_, err := Load(API, MapSource(map[string]string{}))

	require.ErrorIs(t, err, ErrInvalid)
	for _, name := range []string{"APP_ENV", "DATABASE_URL_FILE", "ENGINE_BASE_URL", "TENDER_ACL_BASE_URL", "CATALOG_BASE_URL",
		"CALLER_GATEWAY", "CALLER_OPERATOR", "CALLER_METRICS_SCRAPER", "OTEL_EXPORTER_OTLP_ENDPOINT"} {
		assert.ErrorContains(t, err, name)
	}
	assert.NotContains(t, err.Error(), "TENDER_BASE_URL,")

	_, err = Load(Worker, MapSource(map[string]string{}))
	for _, name := range []string{"WORKER_DATABASE_URL_FILE", "TENDER_BASE_URL", "ENGINE_BASE_URL", "TENDER_QUEUE_URL", "ENGINE_QUEUE_URL", "AWS_REGION"} {
		assert.ErrorContains(t, err, name)
	}
}

func TestLoadRefusesInvalidValues(t *testing.T) {
	cases := map[string]string{
		"APP_ENV": "moon", "LOG_LEVEL": "loud", "HTTP_PORT": "70000", "METRICS_PORT": "x", "SHUTDOWN_GRACE": "0",
		"REBUILD_LEASE_SECONDS": "-1", "REBUILD_POLL_SECONDS": "0", "REBUILD_ENGINE_PAGE_TIMEOUT": "0s", "PG_STATEMENT_TIMEOUT": "0s", "PG_LOCK_TIMEOUT": "abc",
		"DB_MAX_CONNS": "0", "PG_BOUNCER_MODE": "maybe", "OTEL_TRACES_SAMPLER_ARG": "2", "TENDER_ACL_TIMEOUT": "-1s",
	}
	for name, value := range cases {
		env := apiEnv()
		env[name] = value

		_, err := Load(API, MapSource(env))

		require.ErrorIs(t, err, ErrInvalid, name)
		assert.ErrorContains(t, err, name)
	}
}

func TestLoadAllowsPortZeroSoTheOperatingSystemPicksOne(t *testing.T) {
	env := apiEnv()
	env["HTTP_PORT"], env["METRICS_PORT"] = "0", "0"

	cfg, err := Load(API, MapSource(env))

	require.NoError(t, err)
	assert.Equal(t, 0, cfg.Process.HTTPPort)
	assert.Equal(t, 0, cfg.Process.MetricsPort)
}

func TestLoadRefusesDebugLogsInStagingAndProduction(t *testing.T) {
	for _, env := range []string{"staging", "prod"} {
		vars := apiEnv()
		vars["APP_ENV"], vars["LOG_LEVEL"] = env, "debug"

		_, err := Load(API, MapSource(vars))

		assert.ErrorContains(t, err, "debug is refused", env)
	}
	vars := apiEnv()
	vars["LOG_LEVEL"] = "debug"
	_, err := Load(API, MapSource(vars))
	assert.NoError(t, err)
}

func TestLoadRefusesAnUnknownWorkload(t *testing.T) {
	_, err := Load(Workload("cron"), MapSource(apiEnv()))

	assert.ErrorIs(t, err, ErrInvalid)
}

func TestSettingsIgnoreSurroundingSpacesAndEmptyValues(t *testing.T) {
	env := apiEnv()
	env["HTTP_PORT"] = " 9000 "
	env["LOG_LEVEL"] = "  "

	cfg, err := Load(API, MapSource(env))

	require.NoError(t, err)
	assert.Equal(t, 9000, cfg.Process.HTTPPort)
	assert.Equal(t, "info", cfg.Process.LogLevel)
}
