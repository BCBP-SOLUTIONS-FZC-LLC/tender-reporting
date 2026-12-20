// Command server is the API Deployment (LLD §7.1, §8.1): the three user routes and the three mesh routes on HTTP_PORT,
// the probes, and /metrics on METRICS_PORT.
package main

import (
	"context"
	"io"
	"net/http"
	"os"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/cmd/internal/boot"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/cmd/internal/lifecycle"
	httpadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/inbound/http"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/catalog"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/engine"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/readmodel"
	reportstore "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/report"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/state"
	viewstore "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/view"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/tenderacl"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
	reportservice "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/service/report"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/service/tenant"
	viewservice "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/service/view"
)

// systemClock reads the host's clock for the deletion budget.
type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

// requestDeadline bounds a request; an analytics query holds 15 s of it (LLD §7.3).
const requestDeadline = 30 * time.Second

func main() {
	os.Exit(run(config.OSSource(), os.Stderr, boot.SignalStop()))
}

func run(src config.Source, stderr io.Writer, stop <-chan struct{}) int {
	cfg, log, ok := boot.Start(config.API, src, stderr)
	if !ok {
		return 1
	}
	proc, err := build(context.Background(), cfg, log)
	if err != nil {
		log.Error("start failed", map[string]any{"error": err.Error()})
		return 1
	}
	if err := proc.Run(stop); err != nil {
		return 1
	}
	return 0
}

// build opens the API pool, which checks its role at start (LLD §6.1 item 4), and assembles the process.
func build(ctx context.Context, cfg *config.Config, log port.Logger) (*lifecycle.Process, error) {
	m, flush, err := boot.Telemetry(cfg, log)
	if err != nil {
		return nil, err
	}
	app, err := postgres.Open(ctx, postgres.PoolSpec{
		Name: "app", URLFile: cfg.Database.URLFile, MaxConns: cfg.Database.MaxConns, Role: postgres.RoleApp, TenantScoped: true,
	}, cfg.Database, log)
	if err != nil {
		flush()
		return nil, err
	}

	callers := httpadapter.MeshCallers{TenderDeparture: cfg.Callers.TenderDeparture, Operator: cfg.Callers.Operator}
	tx, states := postgres.NewTransactor(app, m), state.New(app)
	tenants := tenant.New(tx, states, readmodel.New(app), systemClock{})
	acl := tenderacl.New(peer.New(peer.TenderACL, cfg.Peers["TENDER_ACL"].BaseURL, nil).WithMetrics(m), cfg.Peers["TENDER_ACL"].Timeout)
	departments := catalog.New(peer.New(peer.Catalog, cfg.Peers["CATALOG"].BaseURL, nil).WithMetrics(m), cfg.Peers["CATALOG"].Timeout, systemClock{}, m)
	reports := reportservice.New(reportservice.Deps{Tx: tx, States: states, Store: reportstore.New(app, cfg.Database.AnalyticsStatementTimeout), ACL: acl, Departments: departments})
	views := viewservice.New(viewservice.Deps{
		Tx: tx, States: states, Store: viewstore.New(app), ACL: acl, Departments: departments,
		Engine: engine.NewTasks(peer.New(peer.WorkflowEngine, cfg.Peers["ENGINE"].BaseURL, nil).WithMetrics(m), cfg.Peers["ENGINE"].Timeout),
	})
	proc := &lifecycle.Process{Log: log, Grace: cfg.Process.ShutdownGrace}
	probe := &http.Client{Timeout: time.Second}
	router, err := httpadapter.NewRouter(httpadapter.Config{
		Gin:             boot.GinConfig(cfg, log),
		AppEnv:          cfg.Process.AppEnv,
		RequestDeadline: requestDeadline,
		DB:              app,
		ShuttingDown:    proc.Draining,
		Info: []httpadapter.Dependency{
			{Name: peer.WorkflowEngine, Ping: httpadapter.PingFunc(peer.Probe(probe, cfg.Peers["ENGINE"].BaseURL))},
			{Name: peer.TenderACL, Ping: httpadapter.PingFunc(peer.Probe(probe, cfg.Peers["TENDER_ACL"].BaseURL))},
			{Name: peer.Catalog, Ping: httpadapter.PingFunc(peer.Probe(probe, cfg.Peers["CATALOG"].BaseURL))},
		},
		Routes:  httpadapter.BuiltRoutes(httpadapter.Services{Callers: callers, Tenants: tenants, Reports: reports, Progress: views, Workload: views}),
		Callers: callers,
		Log:     log,
		Metrics: m,
	})
	if err != nil {
		app.Close()
		flush()
		return nil, err
	}
	proc.Servers = []lifecycle.Server{
		{Name: "http", HTTP: boot.NewServer(cfg.Process.HTTPPort, router)},
		{Name: "metrics", HTTP: boot.NewServer(cfg.Process.MetricsPort, httpadapter.MetricsHandler())},
	}
	proc.Closers = []func(context.Context) error{
		app.DrainAndClose,
		func(context.Context) error { flush(); return nil },
	}
	return proc, nil
}
