// Command jobs runs one CronJob of LLD §7.1 per invocation: jobs <name>. Every CronJob of the image runs this one
// binary.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/inbox"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/cmd/internal/boot"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/metrics"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

const (
	exitOK     = 0
	exitFailed = 1
	exitUsage  = 2
)

type job func(ctx context.Context, cfg *config.Config, log port.Logger) (map[string]int, error)

var jobs = map[string]job{
	"inbox-prune": inboxPrune,
}

func main() {
	os.Exit(run(os.Args[1:], config.OSSource(), os.Stderr))
}

func names() []string { return slices.Sorted(maps.Keys(jobs)) }

func run(args []string, src config.Source, stderr io.Writer) int {
	if len(args) != 1 || jobs[args[0]] == nil {
		_, _ = fmt.Fprintf(stderr, "jobs: usage: jobs <name>; one of %v\n", names())
		return exitUsage
	}
	name := args[0]
	cfg, log, ok := boot.Start(config.Jobs, src, stderr)
	if !ok {
		return exitFailed
	}
	m, flush, err := boot.Telemetry(cfg, log)
	if err != nil {
		log.Error("job failed", map[string]any{"cronjob": name, "error": err.Error()})
		return exitFailed
	}
	defer flush()

	ctx, endSpan := gincommon.NewSpanTracer("tender-reporting/job").StartSpan(context.Background(), "job "+name)
	defer endSpan()
	log = withJob(log, name)

	started := time.Now()
	items, runErr := jobs[name](ctx, cfg, log)
	outcome := port.JobSuccess
	if runErr != nil {
		outcome = port.JobFailure
		log.Error("job failed", map[string]any{"error": runErr.Error()})
	}
	m.JobRun(name, port.JobRun{
		Outcome: outcome, Items: items, Duration: time.Since(started), At: time.Now(),
		Interval: cfg.Process.JobInterval, StaleAfter: cfg.Process.JobStaleAfter,
	})
	if url := cfg.Process.PushgatewayURL; url != "" {
		if err := metrics.Push(ctx, url, name, gincommon.MetricsGatherer()); err != nil {
			log.Error("metrics push failed", map[string]any{"error": err.Error()})
			runErr = errors.Join(runErr, err)
		}
	}
	if runErr != nil {
		return exitFailed
	}
	log.Info("job finished", map[string]any{"items": items})
	return exitOK
}

type jobLog struct {
	port.Logger
	fields map[string]any
}

func withJob(l port.Logger, name string) port.Logger {
	return jobLog{Logger: l, fields: map[string]any{"cronjob": name}}
}

func (l jobLog) merged(f map[string]any) map[string]any {
	out := maps.Clone(l.fields)
	maps.Copy(out, f)
	return out
}

func (l jobLog) Debug(msg string, f map[string]any) { l.Logger.Debug(msg, l.merged(f)) }
func (l jobLog) Info(msg string, f map[string]any)  { l.Logger.Info(msg, l.merged(f)) }
func (l jobLog) Warn(msg string, f map[string]any)  { l.Logger.Warn(msg, l.merged(f)) }
func (l jobLog) Error(msg string, f map[string]any) { l.Logger.Error(msg, l.merged(f)) }

// inboxPrune runs as tr_worker, which holds DELETE on processed_events (LLD §6.1 item 3).
func inboxPrune(ctx context.Context, cfg *config.Config, log port.Logger) (map[string]int, error) {
	pool, err := postgres.Open(ctx, postgres.PoolSpec{
		Name: "job", URLFile: cfg.Database.WorkerURLFile, MaxConns: 2, Role: postgres.RoleWorker,
	}, cfg.Database, log)
	if err != nil {
		return nil, err
	}
	defer pool.Close()
	prunes := map[string]inboxPruner{}
	for _, consumer := range inboxConsumers {
		store, err := inbox.NewStore(pool, consumer)
		if err != nil {
			return nil, fmt.Errorf("inbox store %s: %w", consumer, err)
		}
		prunes[consumer] = store.Prune
	}
	return pruneInbox(ctx, prunes)
}
