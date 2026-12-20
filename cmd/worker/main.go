// Command worker is the worker Deployment (LLD §7.1, §8.1): the probes on HTTP_PORT, /metrics on METRICS_PORT and, as
// the stages build them, the consumers of both queues and the rebuild runner. Its liveness fails when a component has
// not ticked for 90 seconds (LLD §8.1 item 1).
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
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

func main() {
	os.Exit(run(config.OSSource(), os.Stderr, boot.SignalStop()))
}

func run(src config.Source, stderr io.Writer, stop <-chan struct{}) int {
	cfg, log, ok := boot.Start(config.Worker, src, stderr)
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

// build opens the worker pool, which checks its role at start (LLD §6.1 item 4), and assembles the process.
func build(ctx context.Context, cfg *config.Config, log port.Logger) (*lifecycle.Process, error) {
	m, flush, err := boot.Telemetry(cfg, log)
	if err != nil {
		return nil, err
	}
	pool, err := postgres.Open(ctx, postgres.PoolSpec{
		Name: "worker", URLFile: cfg.Database.WorkerURLFile, MaxConns: cfg.Database.WorkerMaxConns, Role: postgres.RoleWorker, TenantScoped: true,
	}, cfg.Database, log)
	if err != nil {
		flush()
		return nil, err
	}

	// A worker has no traffic to drain: it stops claiming, finishes what it holds and exits (LLD §8.1 item 3).
	noDelay := time.Duration(0)
	proc := &lifecycle.Process{Log: log, Grace: cfg.Process.ShutdownGrace, DrainDelay: &noDelay}
	beats := lifecycle.NewHeartbeats(time.Now)
	probe := &http.Client{Timeout: time.Second}
	router := httpadapter.NewProbeRouter(httpadapter.Config{
		Gin:          boot.GinConfig(cfg, log),
		AppEnv:       cfg.Process.AppEnv,
		DB:           pool,
		ShuttingDown: proc.Draining,
		Live:         beats.Alive,
		Info: []httpadapter.Dependency{
			{Name: peer.TenderService, Ping: httpadapter.PingFunc(peer.Probe(probe, cfg.Peers["TENDER"].BaseURL))},
			{Name: peer.WorkflowEngine, Ping: httpadapter.PingFunc(peer.Probe(probe, cfg.Peers["ENGINE"].BaseURL))},
		},
	})
	proc.Servers = []lifecycle.Server{
		{Name: "http", HTTP: boot.NewServer(cfg.Process.HTTPPort, router)},
		{Name: "metrics", HTTP: boot.NewServer(cfg.Process.MetricsPort, httpadapter.MetricsHandler())},
	}
	runs, err := consumers(cfg, pool, m, log, beats.Beat)
	if err != nil {
		_ = pool.DrainAndClose(ctx)
		flush()
		return nil, err
	}
	proc.Background = append(runs, rebuildRunner(cfg, pool, m, log, beats.Beat))
	proc.Closers = []func(context.Context) error{
		pool.DrainAndClose,
		func(context.Context) error { flush(); return nil },
	}
	return proc, nil
}
