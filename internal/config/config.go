// Package config loads the Tender Reporting Service's settings (LLD §8.1, §7.3) and locates its secrets, which arrive as
// mounted files. Every workload reads the same variables; Load checks only the ones its workload needs.
package config

import (
	"fmt"
	"time"
)

type Workload string

const (
	API     Workload = "api"
	Worker  Workload = "worker"
	Jobs    Workload = "jobs"
	Migrate Workload = "migrate"
)

const (
	EnvLocal   = "local"
	EnvDev     = "dev"
	EnvStaging = "staging"
	EnvProd    = "prod"
)

// ServiceName is the service's name in metrics and logs.
const ServiceName = "tender-reporting"

// TenderDepartureCaller is the mesh identity of the Tender Service's departure job (LLD §4.7, §6.2).
const TenderDepartureCaller = "tender-app/tender-departure"

type Config struct {
	Workload Workload
	Process  Process
	Database Database
	Rebuild  Rebuild
	Queues   Queues
	Peers    map[string]Peer
	Callers  Callers
}

type Process struct {
	ServiceName         string
	ObservabilityDomain string
	AppEnv              string
	HTTPPort            int
	MetricsPort         int
	LogLevel            string
	OTLPEndpoint        string
	PushgatewayURL      string
	JobInterval         time.Duration
	JobStaleAfter       time.Duration
	TraceSampleRatio    float64
	ShutdownGrace       time.Duration
}

func (p Process) IsDev() bool { return p.AppEnv == EnvDev || p.AppEnv == EnvLocal }

// Database holds the three secret files of LLD §8.1: the API pooler URL, the worker pooler URL (the worker and the
// CronJob) and the direct migration URL.
type Database struct {
	URLFile          SecretFile
	WorkerURLFile    SecretFile
	MigrationURLFile SecretFile
	PGBouncerMode    bool
	MaxConns         int32
	WorkerMaxConns   int32
	StatementTimeout time.Duration
	// AnalyticsStatementTimeout bounds an analytics query (LLD §7.3).
	AnalyticsStatementTimeout time.Duration
	LockTimeout               time.Duration
}

// Rebuild is the runner's lease and claim interval (LLD §8.1 `rebuild.*`).
type Rebuild struct {
	LeaseSeconds int
	Poll         time.Duration
	// EnginePageTimeout bounds one page of the engine's open-task read, which is 5 seconds where the workload view's
	// task list takes 2 (LLD §7.3).
	EnginePageTimeout time.Duration
}

// Queues are the two consumed SQS queues (LLD §8.1 `queues.*`).
type Queues struct {
	TenderURL   string
	EngineURL   string
	Region      string
	EndpointURL string
}

type Peer struct {
	BaseURL string
	Timeout time.Duration
}

// Callers are the mesh principals of LLD §6.2.
type Callers struct {
	Gateway         string
	TenderDeparture string
	Operator        string
	MetricsScraper  string
}

func Load(workload Workload, src Source) (*Config, error) {
	switch workload {
	case API, Worker, Jobs, Migrate:
	default:
		return nil, fmt.Errorf("%w: unknown workload %q", ErrInvalid, workload)
	}
	r := &reader{src: src}
	cfg := &Config{Workload: workload}
	cfg.Process = loadProcess(r, workload)
	cfg.Database = loadDatabase(r, workload)
	cfg.Rebuild = loadRebuild(r)
	cfg.Queues = loadQueues(r, workload)
	cfg.Peers = loadPeers(r, workload)
	cfg.Callers = loadCallers(r, workload)
	if err := r.err(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func loadProcess(r *reader, w Workload) Process {
	p := Process{
		ServiceName:         r.str("SERVICE_NAME", ServiceName),
		ObservabilityDomain: r.str("OBSERVABILITY_DOMAIN", "tender_management"),
		AppEnv:              r.required("APP_ENV", true),
		HTTPPort:            r.port("HTTP_PORT", 8080),
		MetricsPort:         r.port("METRICS_PORT", 9090),
		LogLevel:            r.str("LOG_LEVEL", "info"),
		OTLPEndpoint:        r.required("OTEL_EXPORTER_OTLP_ENDPOINT", w != Migrate),
		PushgatewayURL:      r.str("PROMETHEUS_PUSHGATEWAY_URL", ""),
		JobInterval:         time.Duration(r.integer("JOB_INTERVAL_SECONDS", 0)) * time.Second,
		JobStaleAfter:       time.Duration(r.integer("JOB_STALE_AFTER_SECONDS", 0)) * time.Second,
		ShutdownGrace:       time.Duration(r.count("SHUTDOWN_GRACE", 25)) * time.Second,
	}
	switch p.AppEnv {
	case "", EnvLocal, EnvDev, EnvStaging, EnvProd:
	default:
		r.invalid = append(r.invalid, "APP_ENV (local, dev, staging or prod)")
	}
	switch p.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		r.invalid = append(r.invalid, "LOG_LEVEL (debug, info, warn or error)")
	}
	if p.LogLevel == "debug" && (p.AppEnv == EnvStaging || p.AppEnv == EnvProd) {
		r.invalid = append(r.invalid, "LOG_LEVEL (debug is refused in staging and production)")
	}
	sampleDefault := 0.1
	if p.IsDev() {
		sampleDefault = 1.0
	}
	p.TraceSampleRatio = r.float("OTEL_TRACES_SAMPLER_ARG", sampleDefault)
	if p.TraceSampleRatio > 1 {
		r.invalid = append(r.invalid, "OTEL_TRACES_SAMPLER_ARG (a ratio from 0 to 1)")
	}
	return p
}

func loadDatabase(r *reader, w Workload) Database {
	return Database{
		URLFile:                   SecretFile(r.required("DATABASE_URL_FILE", w == API)),
		WorkerURLFile:             SecretFile(r.required("WORKER_DATABASE_URL_FILE", w == Worker || w == Jobs)),
		MigrationURLFile:          SecretFile(r.required("MIGRATION_DATABASE_URL_FILE", w == Migrate)),
		PGBouncerMode:             r.boolean("PG_BOUNCER_MODE", true),
		MaxConns:                  r.conns("DB_MAX_CONNS", 20),
		WorkerMaxConns:            r.conns("WORKER_DB_MAX_CONNS", 10),
		StatementTimeout:          r.limit("PG_STATEMENT_TIMEOUT", 5*time.Second),
		AnalyticsStatementTimeout: r.limit("PG_ANALYTICS_STATEMENT_TIMEOUT", 15*time.Second),
		LockTimeout:               r.limit("PG_LOCK_TIMEOUT", 2*time.Second),
	}
}

func loadRebuild(r *reader) Rebuild {
	return Rebuild{
		LeaseSeconds: int(r.count("REBUILD_LEASE_SECONDS", 120)),
		Poll:         time.Duration(r.count("REBUILD_POLL_SECONDS", 10)) * time.Second,

		EnginePageTimeout: r.limit("REBUILD_ENGINE_PAGE_TIMEOUT", 5*time.Second),
	}
}

func loadQueues(r *reader, w Workload) Queues {
	need := w == Worker
	return Queues{
		TenderURL:   r.required("TENDER_QUEUE_URL", need),
		EngineURL:   r.required("ENGINE_QUEUE_URL", need),
		Region:      r.required("AWS_REGION", need),
		EndpointURL: r.str("AWS_ENDPOINT_URL", ""),
	}
}

// loadPeers reads the peers a workload calls (LLD §6.2 egress): the API the engine, the Tender ACL Service and the
// Catalog; the worker the Tender Service and the engine. The timeouts are those of LLD §7.3.
func loadPeers(r *reader, w Workload) map[string]Peer {
	api, worker := w == API, w == Worker
	return map[string]Peer{
		"TENDER":     {BaseURL: r.required("TENDER_BASE_URL", worker), Timeout: r.limit("TENDER_TIMEOUT", 5*time.Second)},
		"ENGINE":     {BaseURL: r.required("ENGINE_BASE_URL", api || worker), Timeout: r.limit("ENGINE_TIMEOUT", 2*time.Second)},
		"TENDER_ACL": {BaseURL: r.required("TENDER_ACL_BASE_URL", api), Timeout: r.limit("TENDER_ACL_TIMEOUT", 250*time.Millisecond)},
		"CATALOG":    {BaseURL: r.required("CATALOG_BASE_URL", api), Timeout: r.limit("CATALOG_TIMEOUT", time.Second)},
	}
}

func loadCallers(r *reader, w Workload) Callers {
	need := w == API
	return Callers{
		Gateway:         r.required("CALLER_GATEWAY", need),
		TenderDeparture: r.str("CALLER_TENDER_DEPARTURE", TenderDepartureCaller),
		Operator:        r.required("CALLER_OPERATOR", need),
		MetricsScraper:  r.required("CALLER_METRICS_SCRAPER", need),
	}
}
