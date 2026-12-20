package config

import (
	"strings"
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
	assert.Equal(t, "tender-reporting", cfg.Process.ServiceName)
	assert.Equal(t, "tender_management", cfg.Process.ObservabilityDomain)
	assert.Equal(t, "info", cfg.Process.LogLevel)
	assert.Equal(t, 8080, cfg.Process.HTTPPort)
	assert.Equal(t, 9090, cfg.Process.MetricsPort)
	assert.Equal(t, int32(20), cfg.Database.MaxConns)
	assert.Equal(t, int32(10), cfg.Database.WorkerMaxConns)
	assert.Equal(t, 2*time.Second, cfg.Database.LockTimeout)
	assert.Equal(t, time.Second, cfg.Peers["CATALOG"].Timeout)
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

func TestLoadJobsLeavesThePushgatewayAndTheIntervalsUnsetAndNamesWhatIsMissing(t *testing.T) {
	cfg, err := Load(Jobs, MapSource(map[string]string{
		"APP_ENV": "prod", "OTEL_EXPORTER_OTLP_ENDPOINT": "otel:4317", "WORKER_DATABASE_URL_FILE": "/secrets/worker",
	}))

	require.NoError(t, err)
	assert.Empty(t, cfg.Process.PushgatewayURL)
	assert.Zero(t, cfg.Process.JobInterval)
	assert.Zero(t, cfg.Process.JobStaleAfter)

	_, err = Load(Jobs, MapSource(map[string]string{}))

	require.ErrorIs(t, err, ErrInvalid)
	for _, name := range []string{"APP_ENV", "OTEL_EXPORTER_OTLP_ENDPOINT", "WORKER_DATABASE_URL_FILE"} {
		assert.ErrorContains(t, err, name)
	}
	for _, name := range []string{"PROMETHEUS_PUSHGATEWAY_URL", "JOB_INTERVAL_SECONDS", "JOB_STALE_AFTER_SECONDS", "DATABASE_URL_FILE,"} {
		assert.NotContains(t, err.Error(), name, "optional for jobs")
	}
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
	cases := []struct{ name, value string }{
		{"APP_ENV", "moon"}, {"LOG_LEVEL", "loud"}, {"HTTP_PORT", "70000"}, {"HTTP_PORT", "65536"}, {"HTTP_PORT", "-1"}, {"HTTP_PORT", "x"},
		{"METRICS_PORT", "x"}, {"METRICS_PORT", "65536"}, {"METRICS_PORT", "-1"}, {"SHUTDOWN_GRACE", "0"},
		{"REBUILD_LEASE_SECONDS", "-1"}, {"REBUILD_POLL_SECONDS", "0"}, {"REBUILD_ENGINE_PAGE_TIMEOUT", "0s"}, {"PG_STATEMENT_TIMEOUT", "0s"},
		{"PG_LOCK_TIMEOUT", "abc"}, {"PG_BOUNCER_MODE", "maybe"}, {"TENDER_ACL_TIMEOUT", "-1s"},
		{"DB_MAX_CONNS", "0"}, {"DB_MAX_CONNS", "-1"}, {"DB_MAX_CONNS", "2147483648"}, {"DB_MAX_CONNS", "many"},
		{"WORKER_DB_MAX_CONNS", "0"}, {"WORKER_DB_MAX_CONNS", "2147483648"}, {"WORKER_DB_MAX_CONNS", "many"},
		{"OTEL_TRACES_SAMPLER_ARG", "2"}, {"OTEL_TRACES_SAMPLER_ARG", "1.0001"}, {"OTEL_TRACES_SAMPLER_ARG", "-0.1"},
		{"OTEL_TRACES_SAMPLER_ARG", "NaN"}, {"OTEL_TRACES_SAMPLER_ARG", "Inf"}, {"OTEL_TRACES_SAMPLER_ARG", "-Inf"}, {"OTEL_TRACES_SAMPLER_ARG", "half"},
	}
	for _, tc := range cases {
		t.Run(tc.name+"="+tc.value, func(t *testing.T) {
			env := apiEnv()
			env[tc.name] = tc.value

			_, err := Load(API, MapSource(env))

			require.ErrorIs(t, err, ErrInvalid)
			assert.ErrorContains(t, err, tc.name)
			if strings.HasSuffix(tc.name, "DB_MAX_CONNS") && (tc.value == "0" || tc.value == "2147483648") {
				assert.ErrorContains(t, err, "from 1 to 2147483647")
			}
		})
	}
}

func TestLoadAcceptsTheBoundariesOfPortsPoolSizesAndTheSampleRatio(t *testing.T) {
	cases := []struct {
		name  string
		set   map[string]string
		check func(t *testing.T, cfg *Config)
	}{
		{"lowest ports", map[string]string{"HTTP_PORT": "1", "METRICS_PORT": "1"}, func(t *testing.T, c *Config) {
			assert.Equal(t, 1, c.Process.HTTPPort)
			assert.Equal(t, 1, c.Process.MetricsPort)
		}},
		{"highest ports", map[string]string{"HTTP_PORT": "65535", "METRICS_PORT": "65535"}, func(t *testing.T, c *Config) {
			assert.Equal(t, 65535, c.Process.HTTPPort)
			assert.Equal(t, 65535, c.Process.MetricsPort)
		}},
		{"smallest pools", map[string]string{"DB_MAX_CONNS": "1", "WORKER_DB_MAX_CONNS": "1"}, func(t *testing.T, c *Config) {
			assert.Equal(t, int32(1), c.Database.MaxConns)
			assert.Equal(t, int32(1), c.Database.WorkerMaxConns)
		}},
		{"largest pools", map[string]string{"DB_MAX_CONNS": "2147483647", "WORKER_DB_MAX_CONNS": "2147483647"}, func(t *testing.T, c *Config) {
			assert.Equal(t, int32(2147483647), c.Database.MaxConns)
			assert.Equal(t, int32(2147483647), c.Database.WorkerMaxConns)
		}},
		{"sample ratio 0", map[string]string{"OTEL_TRACES_SAMPLER_ARG": "0"}, func(t *testing.T, c *Config) { assert.Zero(t, c.Process.TraceSampleRatio) }},
		{"sample ratio 1", map[string]string{"OTEL_TRACES_SAMPLER_ARG": "1"}, func(t *testing.T, c *Config) { assert.Equal(t, 1.0, c.Process.TraceSampleRatio) }},
		{"sample ratio 0.25 in prod", map[string]string{"APP_ENV": "prod", "OTEL_TRACES_SAMPLER_ARG": "0.25"}, func(t *testing.T, c *Config) {
			assert.Equal(t, 0.25, c.Process.TraceSampleRatio)
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			env := apiEnv()
			for k, v := range tc.set {
				env[k] = v
			}

			cfg, err := Load(API, MapSource(env))

			require.NoError(t, err)
			tc.check(t, cfg)
		})
	}
}

func TestLoadSamplesEveryTraceOnlyInLocalAndDevelopment(t *testing.T) {
	cases := map[string]float64{EnvLocal: 1.0, EnvDev: 1.0, EnvStaging: 0.1, EnvProd: 0.1}
	for appEnv, want := range cases {
		t.Run(appEnv, func(t *testing.T) {
			env := apiEnv()
			env["APP_ENV"] = appEnv

			cfg, err := Load(API, MapSource(env))

			require.NoError(t, err)
			assert.Equal(t, want, cfg.Process.TraceSampleRatio)
			assert.Equal(t, appEnv == EnvLocal || appEnv == EnvDev, cfg.Process.IsDev())
		})
	}
}

func TestLoadReadsEachPeerTimeoutOverride(t *testing.T) {
	env := workerEnv()
	env["CATALOG_BASE_URL"], env["TENDER_ACL_BASE_URL"] = "http://catalog", "http://acl"
	env["TENDER_TIMEOUT"], env["ENGINE_TIMEOUT"] = "7s", "3s"
	env["TENDER_ACL_TIMEOUT"], env["CATALOG_TIMEOUT"] = "400ms", "1500ms"

	cfg, err := Load(Worker, MapSource(env))

	require.NoError(t, err)
	assert.Equal(t, 7*time.Second, cfg.Peers["TENDER"].Timeout)
	assert.Equal(t, 3*time.Second, cfg.Peers["ENGINE"].Timeout)
	assert.Equal(t, 400*time.Millisecond, cfg.Peers["TENDER_ACL"].Timeout)
	assert.Equal(t, 1500*time.Millisecond, cfg.Peers["CATALOG"].Timeout)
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
