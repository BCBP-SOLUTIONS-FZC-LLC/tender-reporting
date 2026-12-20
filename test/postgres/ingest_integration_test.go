//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-events/v2/pkg/events/mock"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	eventsadapter "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/inbound/events"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
	rmstore "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/service/ingest"
)

// dropCounter counts the dropped events by reason.
type dropCounter struct {
	port.NopMetrics
	mu    sync.Mutex
	drops map[string]int
}

func (d *dropCounter) EventDropped(reason string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.drops == nil {
		d.drops = map[string]int{}
	}
	d.drops[reason]++
}

func (d *dropCounter) count(reason string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.drops[reason]
}

// fixedClock answers the same time, so the apply-lag metric needs no host clock.
type fixedClock struct{}

func (fixedClock) Now() time.Time { return t2 }

// ingestRig is the whole event path of the worker over the database: dispatcher, inbox claim, ingest service and store.
type ingestRig struct {
	t       *testing.T
	tenant  uuid.UUID
	metrics *dropCounter
	tender  *eventsadapter.Dispatcher
	engine  *eventsadapter.Dispatcher
	service *ingest.Service
	tx      *postgres.Transactor
}

func newIngestRig(t *testing.T) *ingestRig {
	t.Helper()
	pool, err := openPool(t, postgres.RoleWorker, postgres.PoolSpec{Name: "worker", Role: postgres.RoleWorker, TenantScoped: true}, testDatabase)
	require.NoError(t, err)
	inbox, err := postgres.NewInbox(pool, eventsadapter.ConsumerTender, eventsadapter.ConsumerWorkflow)
	require.NoError(t, err)
	r := &ingestRig{t: t, tenant: newID(), metrics: &dropCounter{}, tx: postgres.NewTransactor(pool, port.NopMetrics{})}
	r.service = ingest.New(rmstore.New(pool), r.metrics, fixedClock{})
	dlq := &mock.DLQPublisher{}
	r.tender = eventsadapter.NewDispatcher(readmodel.StreamTender, eventsadapter.ConsumerTender, inbox, r.service, dlq, r.metrics, nopLog{})
	r.engine = eventsadapter.NewDispatcher(readmodel.StreamWorkflow, eventsadapter.ConsumerWorkflow, inbox, r.service, dlq, r.metrics, nopLog{})
	return r
}

func (r *ingestRig) envelope(typ string, at time.Time, payload map[string]any) events.Envelope[json.RawMessage] {
	raw, err := json.Marshal(payload)
	require.NoError(r.t, err)
	return events.Envelope[json.RawMessage]{ID: newID().String(), Type: typ, Source: "test", TenantID: r.tenant.String(), Timestamp: at, Payload: raw}
}

func (r *ingestRig) details(tender uuid.UUID, seq int, sector string) map[string]any {
	return map[string]any{"tender_id": tender, "chain_seq": seq, "restricted": false, "sector": sector}
}

func (r *ingestRig) scan(sql string, args []any, dest ...any) {
	r.t.Helper()
	require.NoError(r.t, admin(r.t).QueryRow(context.Background(), sql, append([]any{r.tenant}, args...)...).Scan(dest...), sql)
}

func (r *ingestRig) inboxRows(eventID string) int {
	r.t.Helper()
	var n int
	require.NoError(r.t, admin(r.t).QueryRow(context.Background(), `SELECT count(*) FROM processed_events WHERE event_id = $1::uuid`, eventID).Scan(&n))
	return n
}

func (r *ingestRig) tenderRows(generation int) int {
	r.t.Helper()
	var n int
	r.scan(`SELECT count(*) FROM rm_tender WHERE tenant_id = $1 AND generation = $2`, []any{generation}, &n)
	return n
}

func TestFirstEventOfAnUnknownTenantInsertsItsRowAppliesItselfAndRequestsTheSeed(t *testing.T) {
	r := newIngestRig(t)
	tender := newID()
	env := r.envelope("TenderDetailsChanged", t1, r.details(tender, 3, "energy"))

	require.NoError(t, r.tender.Handle(context.Background(), env))

	var generation int
	var requested *time.Time
	var applied time.Time
	r.scan(`SELECT current_generation, rebuild_requested_at, last_applied_at FROM tenant_state WHERE tenant_id = $1`, nil, &generation, &requested, &applied)
	assert.Equal(t, 1, generation)
	assert.NotNil(t, requested)
	assert.True(t, applied.Equal(t1))
	var sector string
	r.scan(`SELECT sector FROM rm_tender WHERE tenant_id = $1 AND generation = 1`, nil, &sector)
	assert.Equal(t, "energy", sector)
	assert.Equal(t, 1, r.inboxRows(env.ID))
}

func TestTwoFirstEventsOfOneTenantInsertOneRowAndBothApply(t *testing.T) {
	r := newIngestRig(t)
	first, second := newID(), newID()
	envs := []events.Envelope[json.RawMessage]{
		r.envelope("TenderDetailsChanged", t1, r.details(first, 1, "energy")),
		r.envelope("TenderDetailsChanged", t1, r.details(second, 1, "rail")),
	}

	var wg sync.WaitGroup
	errs := make([]error, len(envs))
	for i := range envs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = r.tender.Handle(context.Background(), envs[i])
		}()
	}
	wg.Wait()

	assert.NoError(t, errs[0])
	assert.NoError(t, errs[1])
	var states int
	r.scan(`SELECT count(*) FROM tenant_state WHERE tenant_id = $1`, nil, &states)
	assert.Equal(t, 1, states)
	assert.Equal(t, 2, r.tenderRows(1))
}

func TestEventsApplyToBothGenerationsDuringARebuild(t *testing.T) {
	r := newIngestRig(t)
	tender := newID()
	require.NoError(t, r.tender.Handle(context.Background(), r.envelope("TenderDetailsChanged", t0, r.details(tender, 1, "energy"))))
	_, err := admin(t).Exec(context.Background(), `UPDATE tenant_state SET rebuilding_generation = 2 WHERE tenant_id = $1`, r.tenant)
	require.NoError(t, err)

	require.NoError(t, r.tender.Handle(context.Background(), r.envelope("TenderDetailsChanged", t1, r.details(tender, 2, "rail"))))

	var current, rebuilding string
	r.scan(`SELECT (SELECT sector FROM rm_tender WHERE tenant_id = $1 AND generation = 1), (SELECT sector FROM rm_tender WHERE tenant_id = $1 AND generation = 2)`,
		nil, &current, &rebuilding)
	assert.Equal(t, "rail", current)
	assert.Equal(t, "rail", rebuilding)
}

func TestLastAppliedAtOnlyMovesForward(t *testing.T) {
	r := newIngestRig(t)
	tender := newID()

	require.NoError(t, r.tender.Handle(context.Background(), r.envelope("TenderDetailsChanged", t2, r.details(tender, 2, "a"))))
	require.NoError(t, r.tender.Handle(context.Background(), r.envelope("TenderDetailsChanged", t1, r.details(tender, 3, "b"))))

	var applied time.Time
	r.scan(`SELECT last_applied_at FROM tenant_state WHERE tenant_id = $1`, nil, &applied)
	assert.True(t, applied.Equal(t2))
}

func TestAnEventOfADeletedTenantIsDroppedWithoutAnInboxRow(t *testing.T) {
	r := newIngestRig(t)
	_, err := admin(t).Exec(context.Background(), `INSERT INTO tenant_state (tenant_id, deleted_at) VALUES ($1, $2)`, r.tenant, t0)
	require.NoError(t, err)
	env := r.envelope("TenderDetailsChanged", t1, r.details(newID(), 1, "energy"))

	require.NoError(t, r.tender.Handle(context.Background(), env))
	require.NoError(t, r.tender.Handle(context.Background(), env), "the redelivery is dropped the same way")

	assert.Equal(t, 0, r.tenderRows(1))
	assert.Equal(t, 0, r.inboxRows(env.ID))
	assert.Equal(t, 2, r.metrics.count("deleted_tenant"))
	var requested *time.Time
	r.scan(`SELECT rebuild_requested_at FROM tenant_state WHERE tenant_id = $1`, nil, &requested)
	assert.Nil(t, requested, "a deleted tenant is never rebuilt")
}

func TestATenderEventBeforeTheRestoreCutoffIsDroppedAndRecordedButAnEngineEventIsNot(t *testing.T) {
	r := newIngestRig(t)
	_, err := admin(t).Exec(context.Background(), `INSERT INTO tenant_state (tenant_id, restore_cutoff) VALUES ($1, $2)`, r.tenant, t1)
	require.NoError(t, err)
	before := r.envelope("TenderDetailsChanged", t0, r.details(newID(), 1, "energy"))
	after := r.envelope("TenderDetailsChanged", t2, r.details(newID(), 1, "rail"))
	task := r.envelope("WorkflowTaskCreated", t0, map[string]any{
		"subject_id": newID().String(), "business_key": newID().String(), "task_id": newID(), "node_key": "n", "department_id": newID(),
	})

	require.NoError(t, r.tender.Handle(context.Background(), before))
	require.NoError(t, r.tender.Handle(context.Background(), after))
	require.NoError(t, r.engine.Handle(context.Background(), task))

	assert.Equal(t, 1, r.tenderRows(1), "only the event at or after the cutoff applied")
	assert.Equal(t, 1, r.inboxRows(before.ID), "the dropped event is recorded, so a redelivery stays dropped")
	assert.Equal(t, 1, r.metrics.count("cutoff"))
	var tasks int
	r.scan(`SELECT count(*) FROM rm_task WHERE tenant_id = $1`, nil, &tasks)
	assert.Equal(t, 1, tasks)
}

func TestAnEventDeliveredTwiceAppliesOnce(t *testing.T) {
	r := newIngestRig(t)
	tender := newID()
	env := r.envelope("TenderDetailsChanged", t1, r.details(tender, 1, "energy"))
	require.NoError(t, r.tender.Handle(context.Background(), env))
	_, err := admin(t).Exec(context.Background(), `UPDATE rm_tender SET sector = 'edited' WHERE tenant_id = $1`, r.tenant)
	require.NoError(t, err)

	require.NoError(t, r.tender.Handle(context.Background(), env))

	var sector string
	r.scan(`SELECT sector FROM rm_tender WHERE tenant_id = $1`, nil, &sector)
	assert.Equal(t, "edited", sector, "the repeated envelope id ran nothing")
}

func TestSameEnvelopeIdIsClaimedPerConsumerKey(t *testing.T) {
	r := newIngestRig(t)
	id := newID().String()
	tenderEnv := r.envelope("TenderDetailsChanged", t1, r.details(newID(), 1, "energy"))
	tenderEnv.ID = id
	taskEnv := r.envelope("WorkflowTaskCreated", t1, map[string]any{
		"subject_id": newID().String(), "business_key": newID().String(), "task_id": newID(), "node_key": "n", "department_id": newID(),
	})
	taskEnv.ID = id

	require.NoError(t, r.tender.Handle(context.Background(), tenderEnv))
	require.NoError(t, r.engine.Handle(context.Background(), taskEnv))

	assert.Equal(t, 2, r.inboxRows(id))
}

// holdOpen runs an event's apply in a transaction that stays open until release closes, and reports when its writes are
// done through applied.
func (r *ingestRig) holdOpen(env events.Envelope[json.RawMessage], applied chan<- struct{}, release <-chan struct{}) (attempts *int, done <-chan error) {
	n := 0
	finished := make(chan error, 1)
	cmds, err := readmodel.Decode(readmodel.StreamTender, env.Type, env.Timestamp, env.Payload)
	require.NoError(r.t, err)
	go func() {
		finished <- r.tx.RunInTenantTx(context.Background(), r.tenant, func(ctx context.Context) error {
			n++
			if err := r.service.Apply(ctx, r.tenant, readmodel.StreamTender, env.Timestamp, cmds); err != nil {
				return err
			}
			select {
			case applied <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-r.t.Context().Done(): // a failed assertion ends the test, which must not leave the transaction open
			}
			return nil
		})
	}()
	return &n, finished
}

func waitFor[T any](t *testing.T, ch <-chan T, what string) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(60 * time.Second):
		require.FailNow(t, "timed out waiting for "+what)
		panic("unreachable")
	}
}

func TestAFlipWaitsForAnEventTransactionInFlight(t *testing.T) {
	r := newIngestRig(t)
	// The tenant's row exists before the held transaction starts, as a flip only waits for a row it can see.
	require.NoError(t, r.tender.Handle(context.Background(), r.envelope("TenderDetailsChanged", t0, r.details(newID(), 1, "seed"))))
	applied, release := make(chan struct{}, 1), make(chan struct{})
	_, done := r.holdOpen(r.envelope("TenderDetailsChanged", t1, r.details(newID(), 1, "energy")), applied, release)
	waitFor(t, applied, "the event to apply")

	flip := begin(t, postgres.RoleWorker, r.tenant)
	err := tryExec(flip, `SELECT 1 FROM tenant_state WHERE tenant_id = $1 FOR UPDATE NOWAIT`, r.tenant)

	var pe *pgconn.PgError
	require.ErrorAs(t, err, &pe)
	assert.Equal(t, "55P03", pe.Code, "the exclusive lock of the flip cannot be taken while an event holds the row")

	close(release)
	require.NoError(t, waitFor(t, done, "the event to commit"))
	flip2 := begin(t, postgres.RoleWorker, r.tenant)
	assert.NoError(t, tryExec(flip2, `SELECT 1 FROM tenant_state WHERE tenant_id = $1 FOR UPDATE NOWAIT`, r.tenant))
}

func TestTwoEventTransactionsOfOneTenantNeverDeadlock(t *testing.T) {
	r := newIngestRig(t)
	require.NoError(t, r.tender.Handle(context.Background(), r.envelope("TenderDetailsChanged", t0, r.details(newID(), 1, "seed"))))
	appliedA, releaseA := make(chan struct{}, 1), make(chan struct{})
	attemptsA, doneA := r.holdOpen(r.envelope("TenderDetailsChanged", t1, r.details(newID(), 1, "a")), appliedA, releaseA)
	waitFor(t, appliedA, "the first event to apply")

	appliedB, releaseB := make(chan struct{}, 1), make(chan struct{})
	close(releaseB)
	attemptsB, doneB := r.holdOpen(r.envelope("TenderDetailsChanged", t2, r.details(newID(), 1, "b")), appliedB, releaseB)
	// The second transaction takes its own shared lock without waiting, then queues behind the first one's update of
	// last_applied_at. Wait until the database shows it waiting on a lock, so the interleaving is the one under test.
	waiting := make(chan struct{})
	go func() {
		defer close(waiting)
		deadline := time.After(60 * time.Second)
		for {
			var n int
			err := admin(t).QueryRow(context.Background(),
				`SELECT count(*) FROM pg_stat_activity WHERE wait_event_type = 'Lock' AND query ILIKE '%last_applied_at%'`).Scan(&n)
			if err == nil && n > 0 {
				return
			}
			select {
			case <-deadline:
				return
			case <-time.After(20 * time.Millisecond):
			}
		}
	}()
	waitFor(t, waiting, "the second event to wait on the first")

	close(releaseA)

	require.NoError(t, waitFor(t, doneA, "the first event"))
	require.NoError(t, waitFor(t, doneB, "the second event"))
	assert.Equal(t, 1, *attemptsA, "no deadlock re-ran the first transaction")
	assert.Equal(t, 1, *attemptsB, "no deadlock re-ran the second transaction")
	var applied time.Time
	r.scan(`SELECT last_applied_at FROM tenant_state WHERE tenant_id = $1`, nil, &applied)
	assert.True(t, applied.Equal(t2))
}
