// Package rebuild is the worker's rebuild runner (LLD §2.3 item 4, §7.1, §7.3): it claims a tenant whose read model is
// to be rebuilt, fills the rebuilding generation page by page from the Tender Service's export and the engine's open
// tasks, flips it to current and removes the generations no reader needs.
package rebuild

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

// Config holds the runner's lease and pace (LLD §7.1, §7.3).
type Config struct {
	// LeaseSeconds is the rebuild lease; it is extended after each page and every LeaseSeconds/2 while the runner waits.
	LeaseSeconds int
	// Poll is the interval between claims when no tenant is due.
	Poll time.Duration
}

// The retry rule of a failed page (LLD §7.3): 15 s doubling to a cap of 5 minutes, 12 attempts, then the runner stops.
const (
	maxAttempts  = 12
	backoffStart = 15 * time.Second
	backoffCap   = 5 * time.Minute
	// purgeBatch is the rows per table of one cleanup transaction (LLD §2.3 item 4.4).
	purgeBatch = 1000
)

// Waiter waits for a duration or the end of the context.
type Waiter interface {
	Wait(ctx context.Context, d time.Duration) error
}

// TimerWaiter waits on the host's timer.
type TimerWaiter struct{}

func (TimerWaiter) Wait(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait: %w", ctx.Err())
	}
}

// Deps are the runner's collaborators. Beat ticks the worker's liveness.
type Deps struct {
	Tx        port.Transactor
	States    port.TenantStates
	ReadModel port.ReadModel
	Tender    port.TenderExport
	Engine    port.EngineTasks
	Metrics   port.Metrics
	Clock     port.Clock
	Waiter    Waiter
	Beat      func()
	Log       port.Logger
}

type Runner struct {
	d   Deps
	cfg Config
}

func New(d Deps, cfg Config) *Runner { return &Runner{d: d, cfg: cfg} }

// Run claims and rebuilds one tenant at a time until the context ends, waiting Poll when none is due and ticking the
// liveness on every pass (LLD §7.1 items 2).
func (r *Runner) Run(ctx context.Context) error {
	for ctx.Err() == nil {
		r.d.Beat()
		n, err := r.Tick(ctx)
		if err != nil {
			r.d.Log.Error("rebuild claim failed", map[string]any{"error": err.Error()})
		}
		if n > 0 && err == nil {
			continue
		}
		if err := r.d.Waiter.Wait(ctx, r.cfg.Poll); err != nil {
			return nil //nolint:nilerr // the context ended: the runner stops
		}
	}
	return nil
}

// Tick sets the seeding gauge, claims at most one tenant and rebuilds it, and answers the number rebuilt. A rebuild that
// fails is counted and logged, not returned: the tenant's lease expires and a runner takes it again.
func (r *Runner) Tick(ctx context.Context) (int, error) {
	if age, err := r.d.States.SeedingAge(ctx); err != nil {
		r.d.Log.Warn("seeding gauge failed", map[string]any{"error": err.Error()})
	} else {
		r.d.Metrics.OldestSeedingAge(age)
	}
	tenants, err := r.d.States.Claim(ctx, r.cfg.LeaseSeconds, 1)
	if err != nil {
		return 0, fmt.Errorf("claim rebuild requests: %w", err)
	}
	for _, tenant := range tenants {
		r.rebuild(ctx, tenant)
	}
	return len(tenants), nil
}

func (r *Runner) rebuild(ctx context.Context, tenant uuid.UUID) {
	fields := map[string]any{"tenant_id": tenant.String()}
	state, found, err := r.state(ctx, tenant)
	if err != nil || !found || state.DeletedAt != nil || state.RebuildingGeneration == nil {
		if err != nil {
			r.fail(fields, err)
		}
		return
	}
	generation := *state.RebuildingGeneration
	fields["generation"] = generation
	started := r.d.Clock.Now()

	// The rows of failed generations go before this one is filled, so they do not pile up while rebuilds keep failing. A
	// batch may follow a batch for longer than the lease, so the lease is extended between them.
	err = r.cleanup(ctx, tenant, fields, func() error {
		return r.retry(ctx, tenant, generation, "extend the lease", false, func() error { return r.extend(ctx, tenant, generation) })
	})
	var snapshot *time.Time
	if err == nil {
		snapshot, err = r.fill(ctx, tenant, generation)
	}
	if err == nil {
		err = r.retry(ctx, tenant, generation, "flip the generation", false, func() error {
			return r.flip(ctx, tenant, generation, snapshot)
		})
	}
	switch {
	case errors.Is(err, port.ErrTenantDeleted) || errors.Is(err, port.ErrLeaseLost):
		r.d.Log.Info("rebuild stopped", withError(fields, err))
		return
	case ctx.Err() != nil && err != nil:
		r.d.Log.Info("rebuild interrupted", withError(fields, err))
		return
	case err != nil:
		r.fail(fields, err)
		return
	}
	r.d.Metrics.RebuildDuration(r.d.Clock.Now().Sub(started))
	r.d.Log.Info("rebuild flipped", fields)
	_ = r.cleanup(ctx, tenant, fields, nil) // only between can fail, and there is none
}

func (r *Runner) fail(fields map[string]any, err error) {
	r.d.Metrics.RebuildFailed()
	r.d.Log.Error("rebuild failed", withError(fields, err))
}

func withError(fields map[string]any, err error) map[string]any {
	out := make(map[string]any, len(fields)+1)
	for k, v := range fields {
		out[k] = v
	}
	out["error"] = err.Error()
	return out
}

func (r *Runner) state(ctx context.Context, tenant uuid.UUID) (state port.TenantState, found bool, err error) {
	err = r.d.Tx.RunInTenantTx(ctx, tenant, func(ctx context.Context) error {
		var err error
		state, found, err = r.d.States.Get(ctx, tenant)
		return err //nolint:wrapcheck // named by the caller
	})
	if err != nil {
		return state, false, fmt.Errorf("read tenant_state: %w", err)
	}
	return state, found, nil
}

// fill reads every export kind and then the engine's open tasks into the rebuilding generation. It answers the newest
// snapshot time of the export pages (LLD §2.3 item 4.2).
func (r *Runner) fill(ctx context.Context, tenant uuid.UUID, generation int32) (*time.Time, error) {
	var snapshot *time.Time
	for _, kind := range readmodel.ExportKinds {
		cursor := ""
		for {
			var page port.ExportPage
			err := r.retry(ctx, tenant, generation, "read "+kind+" export page", true, func() (err error) {
				page, err = r.d.Tender.ExportPage(ctx, tenant, kind, cursor)
				return err //nolint:wrapcheck // named by the retry
			})
			if err != nil {
				return nil, err
			}
			cmds, err := decodeItems(kind, page.Items)
			if err != nil {
				return nil, err
			}
			if err := r.page(ctx, tenant, generation, "apply "+kind+" export page", cmds); err != nil {
				return nil, err
			}
			if snapshot == nil || page.AsOf.After(*snapshot) {
				at := page.AsOf
				snapshot = &at
			}
			if cursor = page.NextCursor; cursor == "" {
				break
			}
		}
	}
	for _, status := range []string{port.TaskReady, port.TaskInProgress} {
		cursor := ""
		for {
			var page port.OpenTaskPage
			err := r.retry(ctx, tenant, generation, "read "+status+" tasks", true, func() (err error) {
				page, err = r.d.Engine.OpenTasks(ctx, tenant, status, cursor)
				return err //nolint:wrapcheck // named by the retry
			})
			if err != nil {
				return nil, err
			}
			var cmds []readmodel.Command
			for _, t := range page.Items {
				if c, ok := readmodel.OpenTaskCommands(t); ok {
					cmds = append(cmds, c...)
				}
			}
			if err := r.page(ctx, tenant, generation, "apply "+status+" tasks", cmds); err != nil {
				return nil, err
			}
			if cursor = page.NextCursor; cursor == "" {
				break
			}
		}
	}
	return snapshot, nil
}

func decodeItems(kind string, items []json.RawMessage) ([]readmodel.Command, error) {
	var cmds []readmodel.Command
	for i, raw := range items {
		c, err := readmodel.DecodeExportItem(kind, raw)
		if err != nil {
			return nil, fmt.Errorf("%s export item %d: %w", kind, i, err)
		}
		cmds = append(cmds, c...)
	}
	return cmds, nil
}

// page applies one page in its own transaction, then extends the lease (LLD §2.3 item 4.2, §6: no peer call inside it).
func (r *Runner) page(ctx context.Context, tenant uuid.UUID, generation int32, what string, cmds []readmodel.Command) error {
	if len(cmds) > 0 {
		err := r.retry(ctx, tenant, generation, what, false, func() error { return r.apply(ctx, tenant, generation, cmds) })
		if err != nil {
			return err
		}
	}
	r.d.Beat()
	return r.retry(ctx, tenant, generation, "extend the lease", false, func() error { return r.extend(ctx, tenant, generation) })
}

// apply writes the commands to the rebuilding generation unless the tenant was deleted or is rebuilt under another
// generation, which it reads under the key-share lock (LLD §2.3 item 9).
func (r *Runner) apply(ctx context.Context, tenant uuid.UUID, generation int32, cmds []readmodel.Command) error {
	return r.d.Tx.RunInTenantTx(ctx, tenant, func(ctx context.Context) error { //nolint:wrapcheck // named by the retry
		gate, found, err := r.d.ReadModel.LockTenant(ctx, tenant)
		if err != nil {
			return fmt.Errorf("lock tenant_state: %w", err)
		}
		if err := checkGate(gate, found, generation); err != nil {
			return err
		}
		for _, c := range cmds {
			if err := r.d.ReadModel.Apply(ctx, tenant, generation, c); err != nil {
				return fmt.Errorf("apply %T: %w", c, err)
			}
		}
		return nil
	})
}

func checkGate(gate port.TenantGate, found bool, generation int32) error {
	switch {
	case !found || gate.DeletedAt != nil:
		return port.ErrTenantDeleted
	case gate.RebuildingGeneration == nil || *gate.RebuildingGeneration != generation:
		return port.ErrLeaseLost
	}
	return nil
}

// extend extends the lease of the generation. When it no longer holds, the tenant's row says why: the deletion marker
// stops the rebuild, as does another runner's newer generation (LLD §2.3 item 7).
func (r *Runner) extend(ctx context.Context, tenant uuid.UUID, generation int32) error {
	var held bool
	var state port.TenantState
	var found bool
	err := r.d.Tx.RunInTenantTx(ctx, tenant, func(ctx context.Context) error {
		var err error
		if held, err = r.d.States.ExtendLease(ctx, tenant, generation, r.cfg.LeaseSeconds); err != nil || held {
			return err //nolint:wrapcheck // named below
		}
		state, found, err = r.d.States.Get(ctx, tenant)
		return err //nolint:wrapcheck // named below
	})
	switch {
	case err != nil:
		return fmt.Errorf("extend the rebuild lease: %w", err)
	case held:
		return nil
	case !found || state.DeletedAt != nil:
		return port.ErrTenantDeleted
	}
	return port.ErrLeaseLost
}

// flip makes the rebuilt generation current under the exclusive lock, which waits for the event transactions in flight
// (LLD §2.3 items 3 and 4.3).
func (r *Runner) flip(ctx context.Context, tenant uuid.UUID, generation int32, snapshot *time.Time) error {
	return r.d.Tx.RunInTenantTx(ctx, tenant, func(ctx context.Context) error { //nolint:wrapcheck // the caller classifies it
		gate, found, err := r.d.States.LockForUpdate(ctx, tenant)
		if err != nil {
			return fmt.Errorf("lock tenant_state for the flip: %w", err)
		}
		if err := checkGate(gate, found, generation); err != nil {
			return err
		}
		flipped, err := r.d.States.Flip(ctx, tenant, generation, snapshot)
		if err != nil {
			return fmt.Errorf("flip the generation: %w", err)
		}
		if !flipped {
			return port.ErrLeaseLost
		}
		return nil
	})
}

// cleanup deletes the rows of every generation that is neither current nor rebuilding, a batch per transaction. A
// failure waits for the next rebuild's cleanup (LLD §2.3 item 4.4, 7).
func (r *Runner) cleanup(ctx context.Context, tenant uuid.UUID, fields map[string]any, between func() error) error {
	for more := true; more && ctx.Err() == nil; {
		err := r.d.Tx.RunInTenantTx(ctx, tenant, func(ctx context.Context) error {
			var err error
			more, err = r.d.ReadModel.Purge(ctx, tenant, false, purgeBatch)
			return err //nolint:wrapcheck // logged below
		})
		if err != nil {
			r.d.Log.Warn("stale generation cleanup failed", withError(fields, err))
			return nil
		}
		r.d.Beat()
		if more && between != nil {
			if err := between(); err != nil {
				return err
			}
		}
	}
	return nil
}

// retry runs fn until it succeeds, waiting 15 s doubling to 5 minutes between attempts and giving up after 12 (LLD §7.3).
// A read is always retried; a write is not when the rebuild is stopped, and a payload that fails its schema never gets
// here.
func (r *Runner) retry(ctx context.Context, tenant uuid.UUID, generation int32, what string, read bool, fn func() error) error {
	wait := backoffStart
	for attempt := 1; ; attempt++ {
		err := fn()
		if err == nil {
			return nil
		}
		stopped := errors.Is(err, port.ErrTenantDeleted) || errors.Is(err, port.ErrLeaseLost)
		if (!read && stopped) || ctx.Err() != nil {
			return err
		}
		if attempt >= maxAttempts {
			return fmt.Errorf("%s: gave up after %d attempts: %w", what, attempt, err)
		}
		r.d.Log.Warn("rebuild page failed", map[string]any{"tenant_id": tenant.String(), "step": what, "attempt": attempt, "error": err.Error()})
		if err := r.pause(ctx, tenant, generation, wait); err != nil {
			return err
		}
		wait = min(wait*2, backoffCap)
	}
}

// maxWaitChunk keeps the ticks of a wait well inside the 90 s after which the worker's liveness fails (LLD §7.1 item 2).
const maxWaitChunk = 30 * time.Second

// pause waits d in chunks of half the lease, at most maxWaitChunk, extending the lease and ticking the liveness after
// each (LLD §7.1 item 2).
func (r *Runner) pause(ctx context.Context, tenant uuid.UUID, generation int32, d time.Duration) error {
	chunk := min(time.Duration(r.cfg.LeaseSeconds)*time.Second/2, maxWaitChunk)
	for d > 0 {
		step := min(d, chunk)
		if err := r.d.Waiter.Wait(ctx, step); err != nil {
			return err
		}
		d -= step
		r.d.Beat()
		if err := r.extend(ctx, tenant, generation); err != nil {
			if errors.Is(err, port.ErrTenantDeleted) || errors.Is(err, port.ErrLeaseLost) {
				return err
			}
			r.d.Log.Warn("lease extension failed", map[string]any{"tenant_id": tenant.String(), "error": err.Error()})
		}
	}
	return nil
}
