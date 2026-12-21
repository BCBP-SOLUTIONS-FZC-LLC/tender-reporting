package main

import (
	"context"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/engine"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/state"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/tender"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/service/rebuild"
)

// rebuildRunner is the rebuild runner (LLD §7.1 item 2): it reads the Tender Service's export and the engine's open
// tasks, so the worker holds the two clients; it ticks its own liveness (LLD §8.1 item 1).
const rebuildBeat = "rebuild-runner"

func rebuildRunner(cfg *config.Config, pool *pgcommon.Pool, m port.Metrics, log port.Logger, beat func(string)) func(context.Context) error {
	r := rebuild.New(rebuild.Deps{
		Tx:        postgres.NewTransactor(pool, m),
		States:    state.New(pool),
		ReadModel: readmodel.New(pool),
		Tender:    tender.NewExport(peer.New(peer.TenderService, cfg.Peers["TENDER"].BaseURL, nil).WithMetrics(m), cfg.Peers["TENDER"].Timeout),
		Engine:    engine.NewTasks(peer.New(peer.WorkflowEngine, cfg.Peers["ENGINE"].BaseURL, nil).WithMetrics(m), cfg.Rebuild.EnginePageTimeout),
		Metrics:   m,
		Clock:     systemClock{},
		Waiter:    rebuild.TimerWaiter{},
		Beat:      func() { beat(rebuildBeat) },
		Log:       log,
	}, rebuild.Config{LeaseSeconds: cfg.Rebuild.LeaseSeconds, Poll: cfg.Rebuild.Poll})
	return r.Run
}
