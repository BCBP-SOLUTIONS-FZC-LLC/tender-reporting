package rebuild

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

var (
	tenant  = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000f1")
	tender  = uuid.MustParse("0198c0a2-0000-7000-8000-000000000001")
	stageID = uuid.MustParse("0198c0a2-0000-7000-8000-000000000010")
	snap1   = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	snap2   = snap1.Add(time.Minute)
	errBang = errors.New("bang")
)

// world is the runner's surroundings: it scripts the peers and the database and keeps a log of what the runner did.
// It fails a peer call made inside a transaction (LLD §7.1 rule: no peer call inside a transaction).
type world struct {
	t    *testing.T
	log  []string
	inTx bool

	state    port.TenantState
	gate     port.TenantGate
	claims   [][]uuid.UUID
	claimErr error

	export     func(kind, cursor string, call int) (port.ExportPage, error)
	exportCall map[string]int
	tasks      func(status, cursor string, call int) (port.OpenTaskPage, error)
	taskCall   map[string]int

	extend    func(call int) (bool, error)
	extended  int
	applyErr  func(call int) error
	applied   int
	flip      func() (bool, error)
	purges    []bool
	purgeErr  error
	waits     []time.Duration
	waitHook  func(n int)
	beats     int
	failures  int
	durations []time.Duration
	seedAge   []time.Duration
	logged    []string

	getErr, seedErr, cmdErr, lockErr, flipErr error
}

func newWorld(t *testing.T) *world {
	gen := int32(2)
	w := &world{
		t: t, state: port.TenantState{TenantID: tenant, CurrentGeneration: 1, RebuildingGeneration: &gen, NextGeneration: 3},
		gate:       port.TenantGate{CurrentGeneration: 1, RebuildingGeneration: &gen},
		exportCall: map[string]int{}, taskCall: map[string]int{},
		export: func(kind, _ string, _ int) (port.ExportPage, error) { return port.ExportPage{AsOf: snap1}, nil },
		tasks:  func(string, string, int) (port.OpenTaskPage, error) { return port.OpenTaskPage{}, nil },
		extend: func(int) (bool, error) { return true, nil },
		flip:   func() (bool, error) { return true, nil },
	}
	return w
}

func (w *world) record(format string, args ...any) {
	w.log = append(w.log, fmt.Sprintf(format, args...))
}

type fakeTx struct {
	port.Transactor
	w *world
}

func (f fakeTx) RunInTenantTx(ctx context.Context, id uuid.UUID, fn func(context.Context) error) error {
	require.Equal(f.w.t, tenant, id)
	f.w.inTx = true
	defer func() { f.w.inTx = false }()
	return fn(ctx)
}

type fakeStates struct {
	port.TenantStates
	w *world
}

func (f fakeStates) Get(context.Context, uuid.UUID) (port.TenantState, bool, error) {
	if f.w.getErr != nil {
		return port.TenantState{}, false, f.w.getErr
	}
	return f.w.state, f.w.state.TenantID != uuid.Nil, nil
}

func (f fakeStates) Claim(_ context.Context, lease, max int) ([]uuid.UUID, error) {
	require.False(f.w.t, f.w.inTx, "a claim reads no tenant row")
	f.w.record("claim %d %d", lease, max)
	if f.w.claimErr != nil {
		return nil, f.w.claimErr
	}
	if len(f.w.claims) == 0 {
		return nil, nil
	}
	out := f.w.claims[0]
	f.w.claims = f.w.claims[1:]
	return out, nil
}

func (f fakeStates) SeedingAge(context.Context) (time.Duration, error) {
	f.w.record("gauge")
	return time.Minute, f.w.seedErr
}

func (f fakeStates) ExtendLease(_ context.Context, _ uuid.UUID, gen int32, lease int) (bool, error) {
	f.w.extended++
	f.w.record("extend %d %d", gen, lease)
	return f.w.extend(f.w.extended)
}

func (f fakeStates) LockForUpdate(context.Context, uuid.UUID) (port.TenantGate, bool, error) {
	f.w.record("lock-for-update")
	return f.w.gate, true, f.w.lockErr
}

func (f fakeStates) Flip(_ context.Context, _ uuid.UUID, gen int32, snapshot *time.Time) (bool, error) {
	at := "none"
	if snapshot != nil {
		at = snapshot.Format(time.RFC3339)
	}
	f.w.record("flip %d %s", gen, at)
	if f.w.flipErr != nil {
		return false, f.w.flipErr
	}
	return f.w.flip()
}

type fakeRM struct {
	port.ReadModel
	w *world
}

func (f fakeRM) LockTenant(context.Context, uuid.UUID) (port.TenantGate, bool, error) {
	require.True(f.w.t, f.w.inTx)
	return f.w.gate, true, nil
}

func (f fakeRM) Apply(_ context.Context, _ uuid.UUID, gen int32, cmd readmodel.Command) error {
	require.True(f.w.t, f.w.inTx)
	f.w.record("apply %d %T", gen, cmd)
	return f.w.cmdErr
}

func (f fakeRM) Purge(_ context.Context, _ uuid.UUID, everything bool, batch int) (bool, error) {
	f.w.record("purge %v %d", everything, batch)
	if f.w.purgeErr != nil {
		return false, f.w.purgeErr
	}
	if len(f.w.purges) == 0 {
		return false, nil
	}
	more := f.w.purges[0]
	f.w.purges = f.w.purges[1:]
	return more, nil
}

// wrappedRM fails an apply the script names, on top of the fake.
type wrappedRM struct {
	fakeRM
}

func (f wrappedRM) LockTenant(ctx context.Context, id uuid.UUID) (port.TenantGate, bool, error) {
	f.w.applied++
	if f.w.applyErr != nil {
		if err := f.w.applyErr(f.w.applied); err != nil {
			return port.TenantGate{}, false, err
		}
	}
	return f.fakeRM.LockTenant(ctx, id)
}

type fakeExport struct{ w *world }

func (f fakeExport) ExportPage(_ context.Context, id uuid.UUID, kind, cursor string) (port.ExportPage, error) {
	require.False(f.w.t, f.w.inTx, "the export is read outside a transaction")
	require.Equal(f.w.t, tenant, id)
	f.w.exportCall[kind]++
	f.w.record("export %s %q", kind, cursor)
	return f.w.export(kind, cursor, f.w.exportCall[kind])
}

type fakeEngine struct{ w *world }

func (f fakeEngine) OpenTasks(_ context.Context, id uuid.UUID, status, cursor string) (port.OpenTaskPage, error) {
	require.False(f.w.t, f.w.inTx, "the task read is outside a transaction")
	require.Equal(f.w.t, tenant, id)
	f.w.taskCall[status]++
	f.w.record("tasks %s %q", status, cursor)
	return f.w.tasks(status, cursor, f.w.taskCall[status])
}

type fakeMetrics struct {
	port.NopMetrics
	w *world
}

func (f fakeMetrics) RebuildFailed()                   { f.w.failures++ }
func (f fakeMetrics) RebuildDuration(d time.Duration)  { f.w.durations = append(f.w.durations, d) }
func (f fakeMetrics) OldestSeedingAge(d time.Duration) { f.w.seedAge = append(f.w.seedAge, d) }

type fakeWaiter struct{ w *world }

func (f fakeWaiter) Wait(ctx context.Context, d time.Duration) error {
	f.w.waits = append(f.w.waits, d)
	if f.w.waitHook != nil {
		f.w.waitHook(len(f.w.waits))
	}
	return ctx.Err()
}

type tickClock struct{ at *time.Time }

func (c tickClock) Now() time.Time {
	now := *c.at
	*c.at = c.at.Add(90 * time.Second)
	return now
}

type captureLog struct{ w *world }

func (l captureLog) Debug(string, map[string]any)      {}
func (l captureLog) Info(msg string, _ map[string]any) { l.w.logged = append(l.w.logged, "info "+msg) }
func (l captureLog) Warn(msg string, _ map[string]any) { l.w.logged = append(l.w.logged, "warn "+msg) }
func (l captureLog) Error(msg string, _ map[string]any) {
	l.w.logged = append(l.w.logged, "error "+msg)
}

func (w *world) runner(wrapApply bool) *Runner {
	start := snap1
	var rm port.ReadModel = fakeRM{w: w}
	if wrapApply {
		rm = wrappedRM{fakeRM{w: w}}
	}
	return New(Deps{
		Tx: fakeTx{w: w}, States: fakeStates{w: w}, ReadModel: rm, Tender: fakeExport{w}, Engine: fakeEngine{w}, Metrics: fakeMetrics{w: w},
		Clock: tickClock{at: &start}, Waiter: fakeWaiter{w}, Beat: func() { w.beats++ }, Log: captureLog{w},
	}, Config{LeaseSeconds: 120, Poll: 10 * time.Second})
}

func item(t *testing.T, v map[string]any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	require.NoError(t, err)
	return b
}

func tenderItem(t *testing.T) json.RawMessage {
	return item(t, map[string]any{
		"tender_id": tender, "chain_seq": 2, "state": "active", "state_changed_at": "2026-12-01T10:00:00Z",
		"received_at": "2026-11-20T08:00:00Z", "restricted": false, "shared_department_ids": []uuid.UUID{}, "departments_version": 1,
	})
}

func taskItem(subject string) readmodel.OpenTask {
	return readmodel.OpenTask{ID: uuid.New(), SubjectID: subject, BusinessKey: stageID.String(), NodeKey: "prep", DepartmentID: uuid.New(), Status: "READY"}
}

func TestRebuildReadsEveryKindThenBothTaskStatusesAndFlipsOnTheNewestSnapshot(t *testing.T) {
	w := newWorld(t)
	w.claims = [][]uuid.UUID{{tenant}}
	// Nothing to remove before the rebuild; two batches after it.
	w.purges = []bool{false, true, false}
	w.export = func(kind, cursor string, _ int) (port.ExportPage, error) {
		switch {
		case kind == "tender" && cursor == "":
			return port.ExportPage{AsOf: snap1, Items: []json.RawMessage{tenderItem(t)}, NextCursor: "p2"}, nil
		case kind == "tender":
			return port.ExportPage{AsOf: snap2, Items: []json.RawMessage{tenderItem(t)}}, nil
		case kind == "exchange_rates":
			return port.ExportPage{AsOf: snap1, Items: []json.RawMessage{item(t, map[string]any{"base_currency": nil, "rates": []any{}, "settings_version": 0})}}, nil
		}
		return port.ExportPage{AsOf: snap1}, nil
	}
	w.tasks = func(status, _ string, _ int) (port.OpenTaskPage, error) {
		if status == "READY" {
			return port.OpenTaskPage{Items: []readmodel.OpenTask{taskItem(tender.String())}}, nil
		}
		return port.OpenTaskPage{}, nil
	}

	n, err := w.runner(false).Tick(t.Context())

	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Equal(t, []string{
		"gauge", "claim 120 1", "purge false 1000",
		"export tender \"\"", "apply 2 readmodel.TenderState", "apply 2 readmodel.TenderDetails", "apply 2 readmodel.TenderDepartments", "apply 2 readmodel.TenderReceived", "extend 2 120",
		"export tender \"p2\"", "apply 2 readmodel.TenderState", "apply 2 readmodel.TenderDetails", "apply 2 readmodel.TenderDepartments", "apply 2 readmodel.TenderReceived", "extend 2 120",
		"export deliverable \"\"", "extend 2 120",
		"export section \"\"", "extend 2 120",
		"export record \"\"", "extend 2 120",
		"export outcome \"\"", "extend 2 120",
		"export exchange_rates \"\"", "apply 2 readmodel.ExchangeRates", "extend 2 120",
		"tasks READY \"\"", "apply 2 readmodel.TaskCreated", "extend 2 120",
		"tasks IN_PROGRESS \"\"", "extend 2 120",
		"lock-for-update", "flip 2 " + snap2.Format(time.RFC3339),
		"purge false 1000", "purge false 1000",
	}, w.log)
	assert.Equal(t, []time.Duration{90 * time.Second}, w.durations, "one rebuild duration, from the runner's clock")
	assert.Zero(t, w.failures)
	assert.Equal(t, []time.Duration{time.Minute}, w.seedAge)
	assert.Positive(t, w.beats)
}

func TestARebuildFirstRemovesTheGenerationsNoLongerNeededAndKeepsItsLeaseBetweenBatches(t *testing.T) {
	w := newWorld(t)
	w.claims = [][]uuid.UUID{{tenant}}
	w.purges = []bool{true, true, false}
	// Every page fails, so the rebuild never reaches the cleanup that follows a flip.
	w.export = func(string, string, int) (port.ExportPage, error) { return port.ExportPage{}, errBang }

	_, err := w.runner(false).Tick(t.Context())

	require.NoError(t, err)
	require.Greater(t, len(w.log), 8)
	assert.Equal(t, []string{
		"gauge", "claim 120 1", "purge false 1000", "extend 2 120", "purge false 1000", "extend 2 120", "purge false 1000",
		`export tender ""`,
	}, w.log[:8])
}

func TestARebuildWhoseLeaseIsLostWhileItRemovesOldGenerationsReadsNothing(t *testing.T) {
	w := newWorld(t)
	w.claims = [][]uuid.UUID{{tenant}}
	w.purges = []bool{true, true}
	w.extend = func(int) (bool, error) {
		other := int32(5)
		w.state.RebuildingGeneration = &other
		return false, nil
	}

	_, err := w.runner(false).Tick(t.Context())

	require.NoError(t, err)
	assert.Zero(t, w.failures)
	assert.Empty(t, w.exportCall)
	assert.Contains(t, w.logged, "info rebuild stopped")
}

func TestRebuildSkipsAnOpenTaskOfAnInstanceThatIsNotATender(t *testing.T) {
	w := newWorld(t)
	w.claims = [][]uuid.UUID{{tenant}}
	w.tasks = func(status, _ string, _ int) (port.OpenTaskPage, error) {
		if status == "READY" {
			return port.OpenTaskPage{Items: []readmodel.OpenTask{taskItem("TND-2026-04471")}}, nil
		}
		return port.OpenTaskPage{}, nil
	}

	_, err := w.runner(false).Tick(t.Context())

	require.NoError(t, err)
	for _, line := range w.log {
		assert.NotContains(t, line, "readmodel.Task")
	}
	assert.Contains(t, w.log, "flip 2 "+snap1.Format(time.RFC3339))
}

func TestARebuildNeverHeldByThisTenantOrAlreadyDeletedDoesNothing(t *testing.T) {
	w := newWorld(t)
	w.claims = [][]uuid.UUID{{tenant}, {tenant}, {tenant}}
	r := w.runner(false)

	w.state.RebuildingGeneration = nil
	_, err := r.Tick(t.Context())
	require.NoError(t, err)

	gen := int32(2)
	w.state.RebuildingGeneration = &gen
	deleted := snap1
	w.state.DeletedAt = &deleted
	_, err = r.Tick(t.Context())
	require.NoError(t, err)

	w.state.TenantID = uuid.Nil
	_, err = r.Tick(t.Context())
	require.NoError(t, err)

	for _, line := range w.log {
		assert.False(t, strings.HasPrefix(line, "export") || strings.HasPrefix(line, "flip"), line)
	}
}

func TestAFailedPageIsRetriedWithBackoffThatDoublesToItsCapAndTheLeaseIsExtendedEveryHalfLease(t *testing.T) {
	w := newWorld(t)
	w.claims = [][]uuid.UUID{{tenant}}
	w.export = func(kind, _ string, call int) (port.ExportPage, error) {
		if kind == "tender" && call <= 7 {
			return port.ExportPage{}, errBang
		}
		return port.ExportPage{AsOf: snap1}, nil
	}

	_, err := w.runner(false).Tick(t.Context())

	require.NoError(t, err)
	assert.Zero(t, w.failures, "the page answered on the eighth attempt")
	want := []time.Duration{15 * time.Second}
	for range 35 { // 30, 60, 120, 240, 300 and 300 s
		want = append(want, 30*time.Second)
	}
	assert.Equal(t, want, w.waits, "15 s doubling to 5 minutes, each wait in chunks of at most 30 s")
	assert.Equal(t, 36+8, w.extended, "one extension per waited chunk and one after each of the eight pages")
}

func TestAWaitUnderALongLeaseTicksTheLivenessWellInsideTheStallLimit(t *testing.T) {
	w := newWorld(t)
	w.claims = [][]uuid.UUID{{tenant}}
	w.export = func(string, string, int) (port.ExportPage, error) { return port.ExportPage{}, errBang }
	r := w.runner(false)
	r.cfg.LeaseSeconds = 3600
	var ticksBefore []int
	w.waitHook = func(int) { ticksBefore = append(ticksBefore, w.beats) }

	_, err := r.Tick(t.Context())

	require.NoError(t, err)
	require.NotEmpty(t, w.waits)
	for i, d := range w.waits {
		assert.LessOrEqual(t, d, 30*time.Second, "wait %d", i) // the liveness fails after 90 s without a tick
	}
	for i := 1; i < len(ticksBefore); i++ {
		assert.Greater(t, ticksBefore[i], ticksBefore[i-1], "a tick between waits %d and %d", i-1, i)
	}
}

func TestARebuildGivesUpAfterTwelveFailedAttemptsAndLeavesTheLeaseToExpire(t *testing.T) {
	w := newWorld(t)
	w.claims = [][]uuid.UUID{{tenant}}
	w.export = func(string, string, int) (port.ExportPage, error) { return port.ExportPage{}, errBang }

	n, err := w.runner(false).Tick(t.Context())

	require.NoError(t, err, "a failed rebuild is counted, not a failed tick")
	assert.Equal(t, 1, n)
	assert.Equal(t, 12, w.exportCall["tender"])
	var waited time.Duration
	for _, d := range w.waits {
		waited += d
	}
	assert.Equal(t, (15+30+60+120+240+6*300)*time.Second, waited, "eleven waits between twelve attempts")
	assert.Equal(t, 1, w.failures)
	assert.Empty(t, w.durations)
	assert.NotContains(t, strings.Join(w.log, "\n"), "flip")
	assert.Equal(t, 1, strings.Count(strings.Join(w.log, "\n"), "purge"), "only the removal before the rebuild")
	assert.Contains(t, w.logged, "error rebuild failed")
}

func TestARebuildStopsQuietlyWhenTheTenantIsDeletedOrTheLeaseIsLost(t *testing.T) {
	cases := map[string]func(w *world){
		"deleted on a lease extension": func(w *world) {
			w.extend = func(int) (bool, error) {
				now := snap1
				w.state.DeletedAt = &now
				return false, nil
			}
		},
		"lease lost on a lease extension": func(w *world) {
			w.extend = func(int) (bool, error) {
				other := int32(5)
				w.state.RebuildingGeneration = &other
				return false, nil
			}
		},
		"the page's own check finds the marker": func(w *world) {
			w.applyErr = func(int) error { return port.ErrTenantDeleted }
		},
		"the page's own check finds another generation": func(w *world) {
			w.applyErr = func(int) error { return port.ErrLeaseLost }
		},
		"the flip finds the lease lost": func(w *world) {
			w.flip = func() (bool, error) { return false, nil }
		},
	}
	for name, setup := range cases {
		w := newWorld(t)
		w.claims = [][]uuid.UUID{{tenant}}
		w.export = func(kind, _ string, _ int) (port.ExportPage, error) {
			if kind == "tender" {
				return port.ExportPage{AsOf: snap1, Items: []json.RawMessage{tenderItem(t)}}, nil
			}
			return port.ExportPage{AsOf: snap1}, nil
		}
		setup(w)

		_, err := w.runner(true).Tick(t.Context())

		require.NoError(t, err, name)
		assert.Zero(t, w.failures, name)
		assert.Empty(t, w.durations, name)
		assert.Equal(t, 1, strings.Count(strings.Join(w.log, "\n"), "purge"), name)
		assert.Contains(t, strings.Join(w.logged, "\n"), "rebuild stopped", name)
	}
}

func TestAFlipOfATenantDeletedOrRebuiltUnderAnotherGenerationStopsQuietly(t *testing.T) {
	for name, gate := range map[string]func(w *world){
		"deleted": func(w *world) { now := snap1; w.gate.DeletedAt = &now },
		"other":   func(w *world) { other := int32(9); w.gate.RebuildingGeneration = &other },
		"none":    func(w *world) { w.gate.RebuildingGeneration = nil },
	} {
		w := newWorld(t)
		w.claims = [][]uuid.UUID{{tenant}}
		gate(w)

		_, err := w.runner(false).Tick(t.Context())

		require.NoError(t, err, name)
		assert.Zero(t, w.failures, name)
		assert.NotContains(t, strings.Join(w.log, "\n"), "flip 2", name)
	}
}

func TestAPageThatFailsItsSchemaFailsTheRebuildWithoutARetry(t *testing.T) {
	w := newWorld(t)
	w.claims = [][]uuid.UUID{{tenant}}
	w.export = func(string, string, int) (port.ExportPage, error) {
		return port.ExportPage{AsOf: snap1, Items: []json.RawMessage{json.RawMessage(`[]`)}}, nil
	}

	_, err := w.runner(false).Tick(t.Context())

	require.NoError(t, err)
	assert.Equal(t, 1, w.exportCall["tender"])
	assert.Equal(t, 1, w.failures)
	assert.Empty(t, w.waits)
}

func TestAnApplyThatFailsTwiceIsRetriedAndTheRebuildGoesOn(t *testing.T) {
	w := newWorld(t)
	w.claims = [][]uuid.UUID{{tenant}}
	w.export = func(kind, _ string, _ int) (port.ExportPage, error) {
		if kind == "tender" {
			return port.ExportPage{AsOf: snap1, Items: []json.RawMessage{tenderItem(t)}}, nil
		}
		return port.ExportPage{AsOf: snap1}, nil
	}
	w.applyErr = func(call int) error {
		if call <= 2 {
			return errBang
		}
		return nil
	}

	_, err := w.runner(true).Tick(t.Context())

	require.NoError(t, err)
	assert.Zero(t, w.failures)
	assert.Equal(t, []time.Duration{15 * time.Second, 30 * time.Second}, w.waits)
	assert.Contains(t, w.log, "flip 2 "+snap1.Format(time.RFC3339))
}

func TestAPassingFaultOfALeaseExtensionOrTheFlipIsRetriedAndTheRebuildGoesOn(t *testing.T) {
	cases := map[string]func(w *world){
		"the extension after a page": func(w *world) {
			w.extend = func(call int) (bool, error) {
				if call == 1 {
					return false, errBang
				}
				return true, nil
			}
		},
		"the flip": func(w *world) {
			failed := false
			w.flip = func() (bool, error) {
				if !failed {
					failed = true
					return false, errBang
				}
				return true, nil
			}
		},
	}
	for name, setup := range cases {
		w := newWorld(t)
		w.claims = [][]uuid.UUID{{tenant}}
		setup(w)

		_, err := w.runner(false).Tick(t.Context())

		require.NoError(t, err, name)
		assert.Zero(t, w.failures, name)
		assert.Len(t, w.durations, 1, name)
		assert.Equal(t, []time.Duration{15 * time.Second}, w.waits, name)
		assert.Equal(t, 1, w.exportCall["tender"], name+": no page is read again")
	}
}

func TestAnExtensionThatErrorsWhileWaitingDoesNotStopTheRetry(t *testing.T) {
	w := newWorld(t)
	w.claims = [][]uuid.UUID{{tenant}}
	w.export = func(kind, _ string, call int) (port.ExportPage, error) {
		if kind == "tender" && call == 1 {
			return port.ExportPage{}, errBang
		}
		return port.ExportPage{AsOf: snap1}, nil
	}
	w.extend = func(call int) (bool, error) {
		if call == 1 {
			return false, errBang
		}
		return true, nil
	}

	_, err := w.runner(false).Tick(t.Context())

	require.NoError(t, err)
	assert.Zero(t, w.failures)
	assert.Contains(t, w.logged, "warn lease extension failed")
}

func TestACleanupThatFailsIsLoggedAndTheFlippedRebuildStillCounts(t *testing.T) {
	w := newWorld(t)
	w.claims = [][]uuid.UUID{{tenant}}
	w.purgeErr = errBang

	_, err := w.runner(false).Tick(t.Context())

	require.NoError(t, err)
	assert.Zero(t, w.failures)
	assert.Len(t, w.durations, 1)
	assert.Contains(t, w.logged, "warn stale generation cleanup failed")
}

func TestADatabaseFaultFailsTheRebuildAndIsCounted(t *testing.T) {
	cases := map[string]func(w *world){
		"reading the tenant row": func(w *world) { w.getErr = errBang },
		"applying a command":     func(w *world) { w.cmdErr = errBang },
		"extending the lease":    func(w *world) { w.extend = func(int) (bool, error) { return false, errBang } },
		"locking for the flip":   func(w *world) { w.lockErr = errBang },
		"flipping":               func(w *world) { w.flipErr = errBang },
		"reading the open tasks": func(w *world) {
			w.tasks = func(string, string, int) (port.OpenTaskPage, error) { return port.OpenTaskPage{}, errBang }
		},
		"the apply lock of a page": func(w *world) { w.applyErr = func(int) error { return errBang } },
	}
	for name, setup := range cases {
		w := newWorld(t)
		w.claims = [][]uuid.UUID{{tenant}}
		w.export = func(kind, _ string, _ int) (port.ExportPage, error) {
			if kind == "tender" {
				return port.ExportPage{AsOf: snap1, Items: []json.RawMessage{tenderItem(t)}}, nil
			}
			return port.ExportPage{AsOf: snap1}, nil
		}
		setup(w)

		_, err := w.runner(true).Tick(t.Context())

		require.NoError(t, err, name)
		assert.Equal(t, 1, w.failures, name)
		assert.Empty(t, w.durations, name)
		if name != "reading the tenant row" {
			assert.Equal(t, 1, strings.Count(strings.Join(w.log, "\n"), "purge"), name)
		}
	}
}

func TestAShutdownDuringTheBackoffIsNoFailure(t *testing.T) {
	w := newWorld(t)
	w.claims = [][]uuid.UUID{{tenant}}
	w.export = func(string, string, int) (port.ExportPage, error) { return port.ExportPage{}, errBang }
	ctx, cancel := context.WithCancel(t.Context())
	w.waitHook = func(int) { cancel() }

	_, err := w.runner(false).Tick(ctx)

	require.NoError(t, err)
	assert.Zero(t, w.failures)
	assert.Contains(t, w.logged, "info rebuild interrupted")
}

func TestAFailedSeedingGaugeIsLoggedAndTheTickGoesOn(t *testing.T) {
	w := newWorld(t)
	w.seedErr = errBang
	w.claims = [][]uuid.UUID{{tenant}}

	n, err := w.runner(false).Tick(t.Context())

	require.NoError(t, err)
	assert.Equal(t, 1, n)
	assert.Empty(t, w.seedAge)
	assert.Contains(t, w.logged, "warn seeding gauge failed")
}

func TestTickWithNothingToClaimDoesNothingAndAFailedClaimIsReturned(t *testing.T) {
	w := newWorld(t)
	n, err := w.runner(false).Tick(t.Context())
	require.NoError(t, err)
	assert.Zero(t, n)

	w.claimErr = errBang
	_, err = w.runner(false).Tick(t.Context())
	assert.ErrorIs(t, err, errBang)
}

func TestRunPollsEveryIntervalTicksItsHeartbeatAndStopsWithItsContext(t *testing.T) {
	w := newWorld(t)
	ctx, cancel := context.WithCancel(t.Context())
	w.waitHook = func(n int) {
		if n == 3 {
			cancel()
		}
	}
	w.claimErr = errBang

	err := w.runner(false).Run(ctx)

	require.NoError(t, err)
	assert.Equal(t, []time.Duration{10 * time.Second, 10 * time.Second, 10 * time.Second}, w.waits)
	assert.GreaterOrEqual(t, w.beats, 3)
	assert.Contains(t, w.logged, "error rebuild claim failed")
}

func TestRunClaimsAgainAtOnceAfterATenantAndWaitsOnlyWhenIdle(t *testing.T) {
	w := newWorld(t)
	w.claims = [][]uuid.UUID{{tenant}, {tenant}}
	ctx, cancel := context.WithCancel(t.Context())
	w.waitHook = func(int) { cancel() }

	require.NoError(t, w.runner(false).Run(ctx))

	claims := 0
	for _, line := range w.log {
		if strings.HasPrefix(line, "claim") {
			claims++
		}
	}
	assert.Equal(t, 3, claims, "two tenants one after the other, then an empty claim that waits")
	assert.Len(t, w.waits, 1)
}

func TestTimerWaiterWaitsForTheDurationAndEndsWithTheContext(t *testing.T) {
	require.NoError(t, TimerWaiter{}.Wait(t.Context(), time.Millisecond))

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	assert.ErrorIs(t, TimerWaiter{}.Wait(ctx, time.Hour), context.Canceled)
}
