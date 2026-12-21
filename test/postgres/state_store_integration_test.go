//go:build integration

package postgres_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
	rmstore "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/state"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/config"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

// stateRig runs the tenant_state operations as the worker (the runner) and as the API (the routes) for one tenant of
// its own. Its pools wait up to a minute for a lock, so a driven interleaving never ends in a lock timeout.
type stateRig struct {
	t               *testing.T
	worker, api     *postgres.Transactor
	workerSt, apiSt *state.Store
	workerRM, apiRM *rmstore.Store
	tenant          uuid.UUID
}

func newStateRig(t *testing.T) *stateRig {
	t.Helper()
	db := config.Database{StatementTimeout: time.Minute, LockTimeout: time.Minute}
	wp, err := openPool(t, postgres.RoleWorker, postgres.PoolSpec{Name: "worker", Role: postgres.RoleWorker, TenantScoped: true}, db)
	require.NoError(t, err)
	ap, err := openPool(t, postgres.RoleApp, postgres.PoolSpec{Name: "app", Role: postgres.RoleApp, TenantScoped: true}, db)
	require.NoError(t, err)
	return &stateRig{
		t: t, worker: postgres.NewTransactor(wp, port.NopMetrics{}), api: postgres.NewTransactor(ap, port.NopMetrics{}),
		workerSt: state.New(wp), apiSt: state.New(ap), workerRM: rmstore.New(wp), apiRM: rmstore.New(ap), tenant: newID(),
	}
}

func (r *stateRig) row() (current int32, rebuilding *int32, next int32, requested, lease, seeded, applied, cutoff, deleted *time.Time) {
	r.t.Helper()
	require.NoError(r.t, admin(r.t).QueryRow(context.Background(), `SELECT current_generation, rebuilding_generation, next_generation,
		rebuild_requested_at, rebuild_lease_until, seeded_at, last_applied_at, restore_cutoff, deleted_at FROM tenant_state WHERE tenant_id = $1`, r.tenant).
		Scan(&current, &rebuilding, &next, &requested, &lease, &seeded, &applied, &cutoff, &deleted))
	return
}

func (r *stateRig) request(cutoff *time.Time) (int32, bool) {
	r.t.Helper()
	var next int32
	var ok bool
	require.NoError(r.t, r.api.RunInTenantTx(context.Background(), r.tenant, func(ctx context.Context) error {
		var err error
		next, ok, err = r.apiSt.RequestRebuild(ctx, r.tenant, cutoff)
		return err
	}))
	return next, ok
}

func (r *stateRig) markDeleted() {
	r.t.Helper()
	require.NoError(r.t, r.api.RunAsDeletion(context.Background(), r.tenant, func(ctx context.Context) error {
		return r.apiSt.MarkDeleted(ctx, r.tenant)
	}))
}

func TestRequestRebuildCreatesTheRowAndRaisesTheCutoffOnlyUpward(t *testing.T) {
	r := newStateRig(t)

	next, ok := r.request(&t1)

	require.True(t, ok)
	assert.Equal(t, int32(2), next, "the first rebuild builds generation 2 beside the empty generation 1")
	_, _, _, requested, _, _, _, cutoff, _ := r.row()
	require.NotNil(t, requested)
	assert.True(t, cutoff.Equal(t1))

	r.request(&t0)
	r.request(nil)
	_, _, _, again, _, _, _, cutoff, _ := r.row()
	assert.True(t, cutoff.Equal(t1), "an earlier cutoff and none leave the cutoff")
	assert.True(t, again.Equal(*requested), "a second request keeps the first request's time")
	r.request(&t2)
	_, _, _, _, _, _, _, cutoff, _ = r.row()
	assert.True(t, cutoff.Equal(t2), "a later cutoff raises it")
}

func TestRequestRebuildOfADeletedTenantIsRefused(t *testing.T) {
	r := newStateRig(t)
	r.markDeleted()

	_, ok := r.request(&t1)

	assert.False(t, ok)
}

func TestMarkDeletedCreatesTheRowAndClearsTheLeaseAndTheRequestKeepingTheFirstMarker(t *testing.T) {
	r := newStateRig(t)
	r.markDeleted()
	_, _, _, requested, lease, _, _, _, first := r.row()
	require.NotNil(t, first, "the row of an unknown tenant is created with the marker")
	assert.Nil(t, requested)
	assert.Nil(t, lease)

	_, err := admin(t).Exec(context.Background(), `UPDATE tenant_state SET rebuild_requested_at = now(), rebuild_lease_until = now() WHERE tenant_id = $1`, r.tenant)
	require.NoError(t, err)
	r.markDeleted()

	_, _, _, requested, lease, _, _, _, second := r.row()
	assert.Nil(t, requested)
	assert.Nil(t, lease)
	assert.True(t, second.Equal(*first))
}

func TestClaimExtendAndFlipFollowTheLeaseAndTheGeneration(t *testing.T) {
	r := newStateRig(t)
	r.request(nil)
	ctx := context.Background()

	var claimed []uuid.UUID
	require.NoError(t, r.worker.RunInTenantTx(ctx, r.tenant, func(ctx context.Context) error {
		var err error
		claimed, err = r.workerSt.Claim(ctx, 120, 1000)
		return err
	}))
	assert.Contains(t, claimed, r.tenant)
	current, rebuilding, next, requested, lease, seeded, _, _, _ := r.row()
	assert.Equal(t, int32(1), current)
	require.NotNil(t, rebuilding)
	assert.Equal(t, int32(2), *rebuilding)
	assert.Equal(t, int32(3), next)
	assert.Nil(t, requested, "the claim takes the request")
	require.NotNil(t, lease)
	assert.Nil(t, seeded)

	state, found, err := r.workerSt.Get(postgres.WithTenant(ctx, r.tenant), r.tenant)
	require.NoError(t, err)
	require.True(t, found)
	require.NotNil(t, state.RebuildingGeneration)
	assert.Equal(t, int32(2), *state.RebuildingGeneration)

	extended := func(generation int32) bool {
		var ok bool
		require.NoError(t, r.worker.RunInTenantTx(ctx, r.tenant, func(ctx context.Context) error {
			var err error
			ok, err = r.workerSt.ExtendLease(ctx, r.tenant, generation, 3600)
			return err
		}))
		return ok
	}
	assert.False(t, extended(7), "another generation holds no lease of this rebuild")
	assert.True(t, extended(2))
	_, _, _, _, longer, _, _, _, _ := r.row()
	assert.True(t, longer.After(*lease))

	flip := func(generation int32, snapshot *time.Time) bool {
		var ok bool
		require.NoError(t, r.worker.RunInTenantTx(ctx, r.tenant, func(ctx context.Context) error {
			var err error
			ok, err = r.workerSt.Flip(ctx, r.tenant, generation, snapshot)
			return err
		}))
		return ok
	}
	assert.False(t, flip(7, nil))
	assert.True(t, flip(2, &t2))
	current, rebuilding, _, _, lease, seeded, applied, _, _ := r.row()
	assert.Equal(t, int32(2), current)
	assert.Nil(t, rebuilding)
	assert.Nil(t, lease)
	assert.NotNil(t, seeded, "the first flip sets seeded_at")
	assert.True(t, applied.Equal(t2), "last_applied_at rises to the snapshot time of a tenant with none")
	assert.False(t, flip(2, nil), "a flipped generation no longer rebuilds")
}

func TestFlipDoesNotLowerLastAppliedAndKeepsAnEarlierSeededAt(t *testing.T) {
	r := newStateRig(t)
	ctx := context.Background()
	_, err := admin(t).Exec(ctx, `INSERT INTO tenant_state (tenant_id, rebuilding_generation, next_generation, seeded_at, last_applied_at)
		VALUES ($1, 2, 3, $2, $3)`, r.tenant, t0, t2)
	require.NoError(t, err)

	require.NoError(t, r.worker.RunInTenantTx(ctx, r.tenant, func(ctx context.Context) error {
		ok, err := r.workerSt.Flip(ctx, r.tenant, 2, &t1)
		assert.True(t, ok)
		return err
	}))

	_, _, _, _, _, seeded, applied, _, _ := r.row()
	assert.True(t, applied.Equal(t2), "an older snapshot does not lower it")
	assert.True(t, seeded.Equal(t0), "only the first flip sets seeded_at")
}

func TestClaimSkipsADeletedTenantAndAHeldLease(t *testing.T) {
	r := newStateRig(t)
	deleted, held := newStateRig(t), newStateRig(t)
	deleted.request(nil)
	deleted.markDeleted()
	held.request(nil)
	ctx := context.Background()
	_, err := admin(t).Exec(ctx, `UPDATE tenant_state SET rebuilding_generation = 2, rebuild_lease_until = now() + interval '1 hour' WHERE tenant_id = $1`, held.tenant)
	require.NoError(t, err)

	var claimed []uuid.UUID
	require.NoError(t, r.worker.RunInTenantTx(ctx, r.tenant, func(ctx context.Context) error {
		var err error
		claimed, err = r.workerSt.Claim(ctx, 120, 1000)
		return err
	}))

	assert.NotContains(t, claimed, deleted.tenant)
	assert.NotContains(t, claimed, held.tenant)
}

// blockedBy waits, within a bound, until a backend waits for a lock the backend holds.
func blockedBy(t *testing.T, holder int32) {
	t.Helper()
	conn := admin(t)
	tick := time.NewTicker(5 * time.Millisecond)
	defer tick.Stop()
	deadline := time.After(30 * time.Second)
	for {
		var n int
		require.NoError(t, conn.QueryRow(context.Background(), `SELECT count(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))`, holder).Scan(&n))
		if n > 0 {
			return
		}
		select {
		case <-tick.C:
		case <-deadline:
			require.FailNow(t, "no backend waited for the lock")
		}
	}
}

func TestTheExclusiveLockWaitsForAnEventTransactionInFlightAndNotForAnotherEvent(t *testing.T) {
	r := newStateRig(t)
	ctx := context.Background()
	r.request(nil)

	// An event transaction holds the row under a key-share lock and stays open.
	event := begin(t, postgres.RoleWorker, r.tenant)
	var holder int32
	require.NoError(t, event.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&holder))
	_, err := event.Exec(ctx, `SELECT 1 FROM tenant_state WHERE tenant_id = $1 FOR KEY SHARE`, r.tenant)
	require.NoError(t, err)

	// A second event transaction takes the same lock and updates last_applied_at without waiting.
	secondDone := make(chan error, 1)
	go func() {
		secondDone <- r.worker.RunInTenantTx(ctx, r.tenant, func(ctx context.Context) error {
			if _, _, err := r.workerRM.LockTenant(ctx, r.tenant); err != nil {
				return err
			}
			return r.workerRM.RaiseLastApplied(ctx, r.tenant, t1)
		})
	}()
	select {
	case err := <-secondDone:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		require.FailNow(t, "a second event transaction waited for the first")
	}

	// The flip's lock waits until the first event transaction ends.
	locked := make(chan error, 1)
	go func() {
		locked <- r.worker.RunInTenantTx(ctx, r.tenant, func(ctx context.Context) error {
			_, _, err := r.workerSt.LockForUpdate(ctx, r.tenant)
			return err
		})
	}()
	blockedBy(t, holder)
	select {
	case err := <-locked:
		require.FailNow(t, "the exclusive lock did not wait for the event transaction", "%v", err)
	default:
	}
	require.NoError(t, event.Commit(ctx))
	select {
	case err := <-locked:
		require.NoError(t, err)
	case <-time.After(30 * time.Second):
		require.FailNow(t, "the exclusive lock never came")
	}
}

func TestSeedingAgeIsAtLeastTheAgeOfATenantThatNeverFlipped(t *testing.T) {
	r := newStateRig(t)
	_, err := admin(t).Exec(context.Background(), `INSERT INTO tenant_state (tenant_id, created_at) VALUES ($1, now() - interval '1 hour')`, r.tenant)
	require.NoError(t, err)

	age, err := r.workerSt.SeedingAge(context.Background())

	require.NoError(t, err)
	assert.GreaterOrEqual(t, age, time.Hour, "the oldest seeding tenant is at least this one")
}

func TestLockForUpdateOfAnUnknownTenantFindsNoRow(t *testing.T) {
	r := newStateRig(t)

	require.NoError(t, r.worker.RunInTenantTx(context.Background(), r.tenant, func(ctx context.Context) error {
		_, found, err := r.workerSt.LockForUpdate(ctx, r.tenant)
		assert.False(t, found)
		return err
	}))
	_, found, err := r.workerSt.Get(postgres.WithTenant(context.Background(), r.tenant), r.tenant)
	require.NoError(t, err)
	assert.False(t, found)
}

func TestTheDeletionRolePurgesTheTenantsRowsAndNoOthers(t *testing.T) {
	r := newStateRig(t)
	other := newStateRig(t)
	seed(t, r.tenant)
	seed(t, other.tenant)

	more := true
	for more {
		require.NoError(t, r.api.RunAsDeletion(context.Background(), r.tenant, func(ctx context.Context) error {
			var err error
			more, err = r.apiRM.Purge(ctx, r.tenant, true, 1)
			return err
		}))
	}

	for _, in := range tenantTables() {
		if in.table == "tenant_state" {
			continue
		}
		var mine, theirs int
		require.NoError(t, admin(t).QueryRow(context.Background(), `SELECT (SELECT count(*) FROM `+in.table+` WHERE tenant_id = $1),
			(SELECT count(*) FROM `+in.table+` WHERE tenant_id = $2)`, r.tenant, other.tenant).Scan(&mine, &theirs))
		assert.Zero(t, mine, in.table)
		assert.Equal(t, 1, theirs, in.table)
	}
}
