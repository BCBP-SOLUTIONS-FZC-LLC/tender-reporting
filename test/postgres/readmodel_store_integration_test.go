//go:build integration

package postgres_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-pgcommon/v2/pkg/pgcommon"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres"
	rmstore "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

// storeRig applies commands for one tenant of its own through the worker pool, one transaction per call.
type storeRig struct {
	t      *testing.T
	tx     *postgres.Transactor
	store  *rmstore.Store
	pool   *pgcommon.Pool
	tenant uuid.UUID
}

func newStoreRig(t *testing.T) *storeRig {
	t.Helper()
	pool, err := openPool(t, postgres.RoleWorker, postgres.PoolSpec{Name: "worker", Role: postgres.RoleWorker, TenantScoped: true}, testDatabase)
	require.NoError(t, err)
	return &storeRig{t: t, tx: postgres.NewTransactor(pool, port.NopMetrics{}), store: rmstore.New(pool), pool: pool, tenant: newID()}
}

func (r *storeRig) apply(generation int32, cmds ...readmodel.Command) {
	r.t.Helper()
	require.NoError(r.t, r.tx.RunInTenantTx(context.Background(), r.tenant, func(ctx context.Context) error {
		for _, c := range cmds {
			if err := r.store.Apply(ctx, r.tenant, generation, c); err != nil {
				return err
			}
		}
		return nil
	}))
}

func (r *storeRig) query(sql string, dest ...any) {
	r.t.Helper()
	require.NoError(r.t, admin(r.t).QueryRow(context.Background(), sql, r.tenant).Scan(dest...), sql)
}

func (r *storeRig) queryArgs(sql string, args []any, dest ...any) {
	r.t.Helper()
	require.NoError(r.t, admin(r.t).QueryRow(context.Background(), sql, append([]any{r.tenant}, args...)...).Scan(dest...), sql)
}

func sptr(s string) *string { return &s }

var (
	t0 = time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	t1 = t0.Add(24 * time.Hour)
	t2 = t0.Add(48 * time.Hour)
)

func TestTenderGroupsGuardOnTheirOwnSequence(t *testing.T) {
	r := newStoreRig(t)
	tender := newID()
	client, other := newID(), newID()
	r.apply(1,
		readmodel.TenderDetails{TenderID: tender, Seq: 5, ClientID: &client, Sector: sptr("energy"), EstimatedValue: sptr("10.50"), Currency: sptr("USD")},
		readmodel.TenderState{TenderID: tender, Seq: 3, State: "active", StateChangedAt: t0},
		readmodel.TenderDepartments{TenderID: tender, Seq: 4, Version: 2, SharedDepartmentIDs: []uuid.UUID{other}},
	)

	// Older sequences change nothing; an equal one replaces its group whole.
	r.apply(1,
		readmodel.TenderDetails{TenderID: tender, Seq: 4, Sector: sptr("rail")},
		readmodel.TenderState{TenderID: tender, Seq: 2, State: "lost", StateChangedAt: t1},
		readmodel.TenderDepartments{TenderID: tender, Seq: 3, Version: 1, SharedDepartmentIDs: []uuid.UUID{}},
	)
	var sector, state *string
	var value *string
	var shared []uuid.UUID
	var detailsSeq, stateSeq, deptSeq, deptVersion int64
	read := `SELECT sector, state, estimated_value::text, shared_department_ids, details_seq, state_seq, departments_seq, departments_version
		FROM rm_tender WHERE tenant_id = $1 AND tender_id = '` + tender.String() + `'`
	r.query(read, &sector, &state, &value, &shared, &detailsSeq, &stateSeq, &deptSeq, &deptVersion)
	assert.Equal(t, "energy", *sector)
	assert.Equal(t, "active", *state)
	assert.Equal(t, "10.50", *value)
	assert.Equal(t, []uuid.UUID{other}, shared)
	assert.Equal(t, []int64{5, 3, 4, 2}, []int64{detailsSeq, stateSeq, deptSeq, deptVersion})

	r.apply(1, readmodel.TenderDetails{TenderID: tender, Seq: 5, Region: sptr("emea")}, readmodel.TenderState{TenderID: tender, Seq: 7, State: "won", StateChangedAt: t1})
	r.query(read, &sector, &state, &value, &shared, &detailsSeq, &stateSeq, &deptSeq, &deptVersion)
	assert.Nil(t, sector, "the details group is replaced whole, so an absent field is null")
	assert.Nil(t, value)
	assert.Equal(t, "won", *state)
	assert.Equal(t, int64(7), stateSeq)
}

func TestReceivedAtIsSetOnceWhateverTheOrder(t *testing.T) {
	r := newStoreRig(t)
	tender := newID()

	r.apply(1, readmodel.TenderReceived{TenderID: tender, ReceivedAt: t1})
	r.apply(1, readmodel.TenderReceived{TenderID: tender, ReceivedAt: t0}, readmodel.TenderState{TenderID: tender, Seq: 1, State: "received", StateChangedAt: t0})

	var received time.Time
	r.queryArgs(`SELECT received_at FROM rm_tender WHERE tenant_id = $1 AND tender_id = $2`, []any{tender}, &received)
	assert.True(t, received.Equal(t1), "the first received_at stands, outside the sequence guard")
}

func TestRestrictedIsOnlyEverSetAndReachesTheOutcomeRowInEitherOrder(t *testing.T) {
	r := newStoreRig(t)
	early, late := newID(), newID()
	outcome := func(tender uuid.UUID, seq int64, restricted bool) readmodel.Outcome {
		return readmodel.Outcome{
			OutcomeID: newID(), TenderID: tender, FinalState: "won", ClosedOn: t0, BidCostByCategory: map[string]string{},
			Competitors: []readmodel.Competitor{}, Restricted: restricted, RecordVersion: 1, Seq: seq,
		}
	}
	// The outcome arrives first, then the restriction.
	oc := outcome(early, 1, false)
	r.apply(1, oc, readmodel.TenderRestricted{TenderID: early})
	// The restriction arrives first, then an outcome that does not carry the flag.
	r.apply(1, readmodel.TenderRestricted{TenderID: late}, outcome(late, 1, false))
	// A later, unrestricted outcome never clears it.
	oc.Seq, oc.Restricted = 2, false
	r.apply(1, oc)

	for _, tender := range []uuid.UUID{early, late} {
		var tenderRestricted, outcomeRestricted bool
		r.queryArgs(`SELECT t.restricted, o.restricted FROM rm_tender t JOIN rm_outcome o USING (tenant_id, generation, tender_id)
			WHERE t.tenant_id = $1 AND t.tender_id = $2`, []any{tender}, &tenderRestricted, &outcomeRestricted)
		assert.True(t, tenderRestricted)
		assert.True(t, outcomeRestricted)
	}
}

func TestAbandonmentFirstCreatesTheRowAndALaterEventFillsOnlyEmptyColumns(t *testing.T) {
	r := newStoreRig(t)
	tender, deliverable, stage, dept, pkg := newID(), newID(), newID(), newID(), newID()
	read := func() (state string, seq int64, stageID, owner *uuid.UUID, key *string, version *int64, packageID *uuid.UUID) {
		r.queryArgs(`SELECT state, seq, stage_id, owning_department_id, deliverable_key, record_version, package_id
			FROM rm_deliverable WHERE tenant_id = $1 AND deliverable_id = $2`, []any{deliverable}, &state, &seq, &stageID, &owner, &key, &version, &packageID)
		return
	}

	r.apply(1, readmodel.DeliverableAbandoned{DeliverableID: deliverable, TenderID: tender, StageID: stage, OwningDepartmentID: dept, OccurredAt: t1, Seq: 6})
	state, seq, stageID, owner, key, version, _ := read()
	assert.Equal(t, "abandoned", state)
	assert.Equal(t, int64(6), seq)
	assert.Equal(t, stage, *stageID)
	assert.Equal(t, dept, *owner)
	assert.Nil(t, key)
	assert.Nil(t, version)

	// The Deliverable's own older event fills the empty columns and leaves the state and the sequence.
	older := readmodel.Deliverable{
		DeliverableID: deliverable, TenderID: tender, StageID: stage, PackageID: &pkg, DeliverableKey: "technical_offer", OwningDepartmentID: dept,
		ContributingDepartmentIDs: []uuid.UUID{}, State: "in_review", RecordVersion: 4, OccurredAt: t0, Seq: 5,
	}
	r.apply(1, older)
	state, seq, _, _, key, version, packageID := read()
	assert.Equal(t, "abandoned", state)
	assert.Equal(t, int64(6), seq)
	assert.Equal(t, "technical_offer", *key)
	assert.Equal(t, pkg, *packageID)
	assert.Nil(t, version, "the record version stays empty until an event at or above the sequence arrives")

	newer := older
	newer.State, newer.Seq, newer.RecordVersion, newer.PackageID = "approved", 8, 5, nil
	r.apply(1, newer)
	state, seq, _, _, _, version, packageID = read()
	assert.Equal(t, "approved", state)
	assert.Equal(t, int64(8), seq)
	assert.Equal(t, int64(5), *version)
	assert.Nil(t, packageID)

	// An abandonment below the stored sequence changes nothing but fills nothing it already holds.
	r.apply(1, readmodel.DeliverableAbandoned{DeliverableID: deliverable, TenderID: tender, StageID: newID(), OwningDepartmentID: newID(), OccurredAt: t2, Seq: 7})
	state, seq, stageID, _, _, _, _ = read()
	assert.Equal(t, "approved", state)
	assert.Equal(t, int64(8), seq)
	assert.Equal(t, stage, *stageID)
}

func TestAnOlderEventDoesNotReplaceTheContributingDepartmentsAnEarlierOneFilled(t *testing.T) {
	r := newStoreRig(t)
	tender, deliverable, stage, dept := newID(), newID(), newID(), newID()
	first, second := newID(), newID()
	contributing := func() (ids []uuid.UUID) {
		r.queryArgs(`SELECT contributing_department_ids FROM rm_deliverable WHERE tenant_id = $1 AND deliverable_id = $2`,
			[]any{deliverable}, &ids)
		return ids
	}
	r.apply(1, readmodel.DeliverableAbandoned{DeliverableID: deliverable, TenderID: tender, StageID: stage, OwningDepartmentID: dept, OccurredAt: t2, Seq: 10})

	older := readmodel.Deliverable{
		DeliverableID: deliverable, TenderID: tender, StageID: stage, DeliverableKey: "technical_offer", OwningDepartmentID: dept,
		ContributingDepartmentIDs: []uuid.UUID{first}, State: "in_review", RecordVersion: 4, OccurredAt: t1, Seq: 5,
	}
	r.apply(1, older)
	assert.Equal(t, []uuid.UUID{first}, contributing())

	older.ContributingDepartmentIDs, older.RecordVersion, older.OccurredAt, older.Seq = []uuid.UUID{second}, 2, t0, 3
	r.apply(1, older)
	assert.Equal(t, []uuid.UUID{first}, contributing())
}

func TestSectionRecordAndOutcomeRowsKeepTheirNewestSequence(t *testing.T) {
	r := newStoreRig(t)
	tender, deliverable, section, record, outcome := newID(), newID(), newID(), newID(), newID()
	r.apply(1,
		readmodel.Section{SectionID: section, TenderID: tender, DeliverableID: deliverable, SectionState: "in_review", OccurredAt: t1, Seq: 4},
		readmodel.Record{RecordID: record, RecordType: readmodel.RecordDecision, TenderID: tender, Kind: sptr("bid"), State: sptr("sealed"), OccurredAt: t1, Seq: 4},
		readmodel.Outcome{
			OutcomeID: outcome, TenderID: tender, FinalState: "withdrawn", BidCostAmount: sptr("900.00"), BidCostCurrency: sptr("EUR"),
			BidCostHours: sptr("12.50"), BidCostByCategory: map[string]string{"travel": "400.00", "legal": "500.00"}, WithdrawnBy: sptr("counterparty"),
			Currency: sptr("USD"), Sector: sptr("energy"), Region: sptr("emea"), ClosedOn: t1, SubmittedAt: &t0,
			Competitors: []readmodel.Competitor{{Name: "Acme", Rank: new(int)}}, RecordVersion: 2, Seq: 4,
		},
	)
	r.apply(1,
		readmodel.Section{SectionID: section, TenderID: tender, DeliverableID: deliverable, SectionState: "draft", OccurredAt: t0, Seq: 3},
		readmodel.Record{RecordID: record, RecordType: readmodel.RecordDecision, TenderID: tender, Kind: sptr("no_bid"), OccurredAt: t0, Seq: 3},
		readmodel.Outcome{OutcomeID: outcome, TenderID: tender, FinalState: "lost", ClosedOn: t0, BidCostByCategory: map[string]string{}, Competitors: []readmodel.Competitor{}, RecordVersion: 1, Seq: 3},
	)

	var sectionState, kind, finalState, currency, withdrawnBy string
	var amount, hours string
	var categories, competitors json.RawMessage
	var closed time.Time
	r.queryArgs(`SELECT s.section_state, r.kind, o.final_state, o.bid_cost_currency, o.withdrawn_by, o.bid_cost_amount::text, o.bid_cost_hours::text,
		o.bid_cost_by_category, o.competitors, o.closed_on::timestamptz
		FROM rm_section s, rm_record r, rm_outcome o WHERE s.tenant_id = $1 AND r.tenant_id = $1 AND o.tenant_id = $1`,
		nil, &sectionState, &kind, &finalState, &currency, &withdrawnBy, &amount, &hours, &categories, &competitors, &closed)
	assert.Equal(t, "in_review", sectionState)
	assert.Equal(t, "bid", kind)
	assert.Equal(t, "withdrawn", finalState)
	assert.Equal(t, "EUR", currency)
	assert.Equal(t, "counterparty", withdrawnBy)
	assert.Equal(t, "900.00", amount)
	assert.Equal(t, "12.50", hours)
	assert.JSONEq(t, `{"travel":"400.00","legal":"500.00"}`, string(categories))
	assert.JSONEq(t, `[{"name":"Acme","rank":0}]`, string(competitors))
}

func TestExchangeRatesReplaceOnAnEqualOrHigherSettingsVersionOnly(t *testing.T) {
	r := newStoreRig(t)
	eur := readmodel.Rate{Currency: "EUR", Rate: "1.0850000000", AsOf: "2026-03-01"}
	gbp := readmodel.Rate{Currency: "GBP", Rate: "1.2700000000", AsOf: "2026-03-02"}
	r.apply(1, readmodel.ExchangeRates{BaseCurrency: sptr("USD"), Rates: []readmodel.Rate{eur}, SettingsVersion: 5})
	r.apply(1, readmodel.ExchangeRates{BaseCurrency: sptr("AED"), Rates: []readmodel.Rate{gbp}, SettingsVersion: 4})

	var base string
	var rates json.RawMessage
	var version int64
	read := `SELECT base_currency, rates, settings_version FROM rm_exchange_rates WHERE tenant_id = $1 AND generation = 1`
	r.query(read, &base, &rates, &version)
	assert.Equal(t, "USD", base)
	assert.JSONEq(t, `[{"currency":"EUR","rate":"1.0850000000","as_of":"2026-03-01"}]`, string(rates))
	assert.Equal(t, int64(5), version)

	r.apply(1, readmodel.ExchangeRates{Rates: []readmodel.Rate{gbp}, SettingsVersion: 5})
	var baseNull *string
	r.query(read, &baseNull, &rates, &version)
	assert.Nil(t, baseNull, "an equal version replaces the whole row, base currency included")
	assert.JSONEq(t, `[{"currency":"GBP","rate":"1.2700000000","as_of":"2026-03-02"}]`, string(rates))
}

type taskRow struct {
	Assignees []uuid.UUID
	Lead      *uuid.UUID
	Due       *time.Time
	Ended     *time.Time
	Reason    *string
	Deliver   *uuid.UUID
}

func (r *storeRig) task(id uuid.UUID) taskRow {
	r.t.Helper()
	var row taskRow
	r.queryArgs(`SELECT assignee_user_ids, lead_user_id, due_at, ended_at, end_reason, deliverable_id FROM rm_task
		WHERE tenant_id = $1 AND task_id = $2`, []any{id}, &row.Assignees, &row.Lead, &row.Due, &row.Ended, &row.Reason, &row.Deliver)
	return row
}

func TestTaskEventsApplyWhateverTheirOrder(t *testing.T) {
	r := newStoreRig(t)
	tender, stage, dept := newID(), newID(), newID()
	alice, bob, carol := newID(), newID(), newID()
	mk := func(id uuid.UUID, holders ...uuid.UUID) readmodel.Task {
		return readmodel.Task{TaskID: id, TenderID: tender, StageID: stage, NodeKey: "prep", DepartmentID: dept, AssigneeUserIDs: holders}
	}

	// A claim and a reassignment before the creation: the creation then fills only what is empty.
	early := newID()
	r.apply(1, readmodel.TaskClaimed{Task: mk(early, alice), ClaimedBy: alice})
	r.apply(1, readmodel.TaskReassigned{Task: mk(early, bob), OldUserID: &alice, NewUserID: bob})
	r.apply(1, readmodel.TaskCreated{Task: mk(early, alice), DueAt: &t1})
	got := r.task(early)
	assert.Equal(t, []uuid.UUID{bob}, got.Assignees, "the holder of the reassignment stands; the creation fills nothing already set")
	assert.Equal(t, bob, *got.Lead, "the lead moved with the assignment")
	assert.True(t, got.Due.Equal(t1), "the empty due date is filled")

	// A reassignment away from someone who is not the lead leaves the lead; one with no old holder adds the new one.
	ordered := newID()
	r.apply(1, readmodel.TaskCreated{Task: mk(ordered, alice, bob)})
	r.apply(1, readmodel.TaskClaimed{Task: mk(ordered, alice, bob), ClaimedBy: bob})
	r.apply(1, readmodel.TaskReassigned{Task: mk(ordered, alice, bob), OldUserID: &alice, NewUserID: carol})
	r.apply(1, readmodel.TaskReassigned{Task: mk(ordered, alice, bob), NewUserID: alice})
	got = r.task(ordered)
	assert.ElementsMatch(t, []uuid.UUID{bob, carol, alice}, got.Assignees)
	assert.Equal(t, bob, *got.Lead)
}

func TestAReassignmentAndTheCreationGiveTheSameHoldersAndLeadInEveryOrder(t *testing.T) {
	r := newStoreRig(t)
	tender, stage, dept := newID(), newID(), newID()
	alice, bob, carol := newID(), newID(), newID()
	// The creation and the engine's open-task read name the holders before the reassignment of the lead, and the
	// reassignment event names the new holder only.
	for _, order := range [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}} {
		id := newID()
		mk := func(holders ...uuid.UUID) readmodel.Task {
			return readmodel.Task{TaskID: id, TenderID: tender, StageID: stage, NodeKey: "prep", DepartmentID: dept, AssigneeUserIDs: holders}
		}
		cmds := []readmodel.Command{
			readmodel.TaskCreated{Task: mk(alice, carol)},
			readmodel.TaskReassigned{Task: mk(bob), OldUserID: &alice, NewUserID: bob},
			readmodel.TaskLeadFilled{Task: mk(alice, carol), LeadUserID: alice},
		}
		for _, i := range order {
			r.apply(1, cmds[i])
		}

		got := r.task(id)
		assert.ElementsMatch(t, []uuid.UUID{bob, carol}, got.Assignees, "order %v", order)
		if assert.NotNil(t, got.Lead, "order %v", order) {
			assert.Equal(t, bob, *got.Lead, "order %v", order)
		}
	}
}

func TestReassignmentsBeforeTheCreationAreReplayedOntoItsHolders(t *testing.T) {
	r := newStoreRig(t)
	tender, stage, dept := newID(), newID(), newID()
	alice, bob, carol, dave := newID(), newID(), newID(), newID()
	type move struct {
		from *uuid.UUID
		to   uuid.UUID
	}
	for name, c := range map[string]struct {
		moves   []move
		holders []uuid.UUID
		lead    uuid.UUID
	}{
		"handed on twice":         {[]move{{&alice, bob}, {&bob, dave}}, []uuid.UUID{carol, dave}, dave},
		"handed back":             {[]move{{&alice, bob}, {&bob, alice}}, []uuid.UUID{alice, carol}, alice},
		"nobody replaced":         {[]move{{nil, dave}}, []uuid.UUID{alice, carol, dave}, alice},
		"replaced by a co-holder": {[]move{{&alice, carol}}, []uuid.UUID{carol}, carol},
	} {
		id := newID()
		mk := func(holders ...uuid.UUID) readmodel.Task {
			return readmodel.Task{TaskID: id, TenderID: tender, StageID: stage, NodeKey: "prep", DepartmentID: dept, AssigneeUserIDs: holders}
		}
		for _, m := range c.moves {
			r.apply(1, readmodel.TaskReassigned{Task: mk(m.to), OldUserID: m.from, NewUserID: m.to})
		}
		r.apply(1, readmodel.TaskCreated{Task: mk(alice, carol)}, readmodel.TaskLeadFilled{Task: mk(alice, carol), LeadUserID: alice})

		got := r.task(id)
		assert.ElementsMatch(t, c.holders, got.Assignees, name)
		if assert.NotNil(t, got.Lead, name) {
			assert.Equal(t, c.lead, *got.Lead, name)
		}
	}
}

func TestEndedTaskNeverChangesAndAnEndBeforeCreationMakesAnEndedRow(t *testing.T) {
	r := newStoreRig(t)
	tender, stage, dept, alice, bob := newID(), newID(), newID(), newID(), newID()
	task := readmodel.Task{TaskID: newID(), TenderID: tender, StageID: stage, NodeKey: "prep", DepartmentID: dept, AssigneeUserIDs: []uuid.UUID{alice}}

	r.apply(1, readmodel.TaskEnded{Task: task, Reason: readmodel.EndFailed, At: t1})
	r.apply(1,
		readmodel.TaskCreated{Task: task, DueAt: &t2},
		readmodel.TaskClaimed{Task: task, ClaimedBy: alice},
		readmodel.TaskReassigned{Task: task, OldUserID: &alice, NewUserID: bob},
		readmodel.TaskEnded{Task: task, Reason: readmodel.EndCompleted, At: t2},
	)

	got := r.task(task.TaskID)
	assert.True(t, got.Ended.Equal(t1))
	assert.Equal(t, "failed", *got.Reason)
	assert.Equal(t, []uuid.UUID{alice}, got.Assignees)
	assert.Nil(t, got.Lead)
	assert.Nil(t, got.Due)
}

func TestTaskMapsToItsDeliverableByTenderStageAndNodeKeyInEitherOrder(t *testing.T) {
	r := newStoreRig(t)
	tender, stage, dept := newID(), newID(), newID()
	deliverable := func(id uuid.UUID, stg uuid.UUID, review string) readmodel.Deliverable {
		return readmodel.Deliverable{
			DeliverableID: id, TenderID: tender, StageID: stg, DeliverableKey: "k", OwningDepartmentID: dept, ContributingDepartmentIDs: []uuid.UUID{},
			State: "in_preparation", PrepareNodeKey: sptr("prep"), ReviewNodeKey: &review, RecordVersion: 1, OccurredAt: t0, Seq: 1,
		}
	}
	task := func(node string, stg uuid.UUID) readmodel.Task {
		return readmodel.Task{TaskID: newID(), TenderID: tender, StageID: stg, NodeKey: node, DepartmentID: dept, AssigneeUserIDs: []uuid.UUID{}}
	}
	d1, otherStage := newID(), newID()
	first, second, wrongStage, wrongNode := task("prep", stage), task("rev", stage), task("prep", otherStage), task("other", stage)

	// A task before its Deliverable is mapped when the Deliverable arrives; one after it is mapped at once.
	r.apply(1, readmodel.TaskCreated{Task: first}, readmodel.TaskCreated{Task: wrongStage}, readmodel.TaskCreated{Task: wrongNode})
	assert.Nil(t, r.task(first.TaskID).Deliver)
	r.apply(1, deliverable(d1, stage, "rev"))
	r.apply(1, readmodel.TaskCreated{Task: second})

	assert.Equal(t, d1, *r.task(first.TaskID).Deliver)
	assert.Equal(t, d1, *r.task(second.TaskID).Deliver)
	assert.Nil(t, r.task(wrongStage.TaskID).Deliver)
	assert.Nil(t, r.task(wrongNode.TaskID).Deliver)

	// An abandonment that creates the Deliverable has no node keys, so it maps nothing.
	abandoned := newID()
	r.apply(1, readmodel.DeliverableAbandoned{DeliverableID: abandoned, TenderID: tender, StageID: otherStage, OwningDepartmentID: dept, OccurredAt: t1, Seq: 1})
	assert.Nil(t, r.task(wrongStage.TaskID).Deliver)
}

func TestEveryGenerationHoldsItsOwnRows(t *testing.T) {
	r := newStoreRig(t)
	tender, deliverable, section, record, outcome, task := newID(), newID(), newID(), newID(), newID(), newID()

	// The same ids in both generations, with a value that tells them apart and an equal sequence or version, so a write
	// that ignored the generation would replace the other's row.
	write := func(generation int32, mark string, rates int64) {
		r.apply(generation,
			readmodel.TenderState{TenderID: tender, Seq: 1, State: mark, StateChangedAt: t0},
			readmodel.Deliverable{DeliverableID: deliverable, TenderID: tender, StageID: newID(), OwningDepartmentID: newID(), ContributingDepartmentIDs: []uuid.UUID{}, State: mark, OccurredAt: t0, Seq: 1},
			readmodel.Section{SectionID: section, TenderID: tender, DeliverableID: deliverable, SectionState: mark, OccurredAt: t0, Seq: 1},
			readmodel.Record{RecordID: record, RecordType: readmodel.RecordDecision, TenderID: tender, Kind: sptr(mark), OccurredAt: t0, Seq: 1},
			readmodel.Outcome{OutcomeID: outcome, TenderID: tender, FinalState: mark, ClosedOn: t0, BidCostByCategory: map[string]string{}, Competitors: []readmodel.Competitor{}, RecordVersion: 1, Seq: 1},
			readmodel.TaskCreated{Task: readmodel.Task{TaskID: task, TenderID: tender, StageID: newID(), NodeKey: mark, DepartmentID: newID(), AssigneeUserIDs: []uuid.UUID{}}},
			readmodel.ExchangeRates{SettingsVersion: rates},
		)
	}
	write(1, "active", 7)
	write(2, "won", 7)

	for name, column := range map[string]string{
		"rm_tender": "state", "rm_deliverable": "state", "rm_section": "section_state", "rm_record": "kind",
		"rm_outcome": "final_state", "rm_task": "node_key", "rm_exchange_rates": "settings_version::text",
	} {
		var rows []string
		r.query(`SELECT array_agg(generation::text || ':' || `+column+` ORDER BY generation) FROM `+name+` WHERE tenant_id = $1`, &rows)
		want := []string{"1:active", "2:won"}
		if name == "rm_exchange_rates" {
			want = []string{"1:7", "2:7"}
		}
		assert.Equal(t, want, rows, name)
	}
}

func TestACommandStopsAtItsFirstFailingStatementAndCommitsNothing(t *testing.T) {
	r := newStoreRig(t)
	kept, failing := newID(), newID()

	// A NUL byte is refused by the server, so the first of the task command's two statements fails. Running the second in
	// the aborted transaction would answer "in failed SQL transaction" (25P02) instead of this error.
	err := r.tx.RunInTenantTx(context.Background(), r.tenant, func(ctx context.Context) error {
		require.NoError(t, r.store.Apply(ctx, r.tenant, 1, readmodel.TenderState{TenderID: kept, Seq: 1, State: "active", StateChangedAt: t0}))
		return r.store.Apply(ctx, r.tenant, 1, readmodel.TaskCreated{Task: readmodel.Task{
			TaskID: failing, TenderID: kept, StageID: newID(), NodeKey: "a\x00b", DepartmentID: newID(), AssigneeUserIDs: []uuid.UUID{},
		}})
	})

	assert.Equal(t, "22021", sqlState(err), "%v", err)
	var rows int
	r.query(`SELECT (SELECT count(*) FROM rm_tender WHERE tenant_id = $1) + (SELECT count(*) FROM rm_task WHERE tenant_id = $1)`, &rows)
	assert.Zero(t, rows)
}

func TestOpenTaskReadFillsALeadOnlyWhereThereIsNone(t *testing.T) {
	r := newStoreRig(t)
	tender, stage, dept, alice, bob := newID(), newID(), newID(), newID(), newID()
	mk := func(id uuid.UUID) readmodel.Task {
		return readmodel.Task{TaskID: id, TenderID: tender, StageID: stage, NodeKey: "prep", DepartmentID: dept, AssigneeUserIDs: []uuid.UUID{alice, bob}}
	}

	// No row yet: the read creates it with the lead. A claim event that arrived first stands over the read.
	fresh, claimed, ended := newID(), newID(), newID()
	r.apply(1, readmodel.TaskLeadFilled{Task: mk(fresh), LeadUserID: alice})
	r.apply(1, readmodel.TaskClaimed{Task: mk(claimed), ClaimedBy: bob})
	r.apply(1, readmodel.TaskLeadFilled{Task: mk(claimed), LeadUserID: alice})
	r.apply(1, readmodel.TaskEnded{Task: mk(ended), Reason: readmodel.EndCompleted, At: t1})
	r.apply(1, readmodel.TaskLeadFilled{Task: mk(ended), LeadUserID: alice})

	assert.Equal(t, alice, *r.task(fresh).Lead)
	assert.Equal(t, bob, *r.task(claimed).Lead, "the lead an event set stands")
	assert.Nil(t, r.task(ended).Lead, "an ended task never changes again")
}

// purgeRig seeds one row per table in each of the generations 1 (current), 2 (rebuilding) and 3 (stale), and purges
// through the stores the service uses.
func (r *storeRig) seedGenerations(generations ...int32) {
	r.t.Helper()
	tender := newID()
	for _, g := range generations {
		r.apply(g,
			readmodel.TenderState{TenderID: tender, Seq: 1, State: "active", StateChangedAt: t0},
			readmodel.Deliverable{DeliverableID: newID(), TenderID: tender, StageID: newID(), OwningDepartmentID: newID(), ContributingDepartmentIDs: []uuid.UUID{}, State: "open", OccurredAt: t0, Seq: 1},
			readmodel.Section{SectionID: newID(), TenderID: tender, DeliverableID: newID(), SectionState: "open", OccurredAt: t0, Seq: 1},
			readmodel.Record{RecordID: newID(), RecordType: readmodel.RecordDecision, TenderID: tender, OccurredAt: t0, Seq: 1},
			readmodel.Outcome{OutcomeID: newID(), TenderID: tender, FinalState: "won", ClosedOn: t0, RecordVersion: 1, Seq: 1},
			readmodel.TaskCreated{Task: readmodel.Task{TaskID: newID(), TenderID: tender, StageID: newID(), NodeKey: "n", DepartmentID: newID(), AssigneeUserIDs: []uuid.UUID{}}},
			readmodel.ExchangeRates{SettingsVersion: 1},
		)
	}
}

func (r *storeRig) rowsByGeneration() map[int32]int {
	r.t.Helper()
	rows, err := admin(r.t).Query(context.Background(), `SELECT generation, count(*) FROM (
		SELECT generation FROM rm_tender WHERE tenant_id = $1 UNION ALL SELECT generation FROM rm_deliverable WHERE tenant_id = $1
		UNION ALL SELECT generation FROM rm_section WHERE tenant_id = $1 UNION ALL SELECT generation FROM rm_record WHERE tenant_id = $1
		UNION ALL SELECT generation FROM rm_outcome WHERE tenant_id = $1 UNION ALL SELECT generation FROM rm_task WHERE tenant_id = $1
		UNION ALL SELECT generation FROM rm_exchange_rates WHERE tenant_id = $1) x GROUP BY generation ORDER BY generation`, r.tenant)
	require.NoError(r.t, err)
	defer rows.Close()
	out := map[int32]int{}
	for rows.Next() {
		var g int32
		var n int
		require.NoError(r.t, rows.Scan(&g, &n))
		out[g] = n
	}
	require.NoError(r.t, rows.Err())
	return out
}

func (r *storeRig) setState(current int32, rebuilding *int32) {
	r.t.Helper()
	_, err := admin(r.t).Exec(context.Background(),
		`INSERT INTO tenant_state (tenant_id, current_generation, rebuilding_generation, next_generation) VALUES ($1, $2, $3, 9)`, r.tenant, current, rebuilding)
	require.NoError(r.t, err)
}

func (r *storeRig) purge(everything bool, batch int) bool {
	r.t.Helper()
	var more bool
	require.NoError(r.t, r.tx.RunInTenantTx(context.Background(), r.tenant, func(ctx context.Context) error {
		var err error
		more, err = r.store.Purge(ctx, r.tenant, everything, batch)
		return err
	}))
	return more
}

func TestPurgeOfStaleGenerationsKeepsTheCurrentAndTheRebuildingOne(t *testing.T) {
	r := newStoreRig(t)
	rebuilding := int32(2)
	r.setState(1, &rebuilding)
	r.seedGenerations(1, 2, 3, 4)
	require.Equal(t, map[int32]int{1: 7, 2: 7, 3: 7, 4: 7}, r.rowsByGeneration())

	more := r.purge(false, 1000)

	assert.False(t, more, "no table gave a whole batch")
	assert.Equal(t, map[int32]int{1: 7, 2: 7}, r.rowsByGeneration())
}

func TestPurgeWorksInBatchesAndReportsThereIsMore(t *testing.T) {
	r := newStoreRig(t)
	r.setState(1, nil)
	r.seedGenerations(1, 2, 3)

	// Two stale generations hold two rows per table, so a batch of 1 leaves one stale row behind in each of the 7 tables.
	stale := func() int {
		rows := r.rowsByGeneration()
		return rows[2] + rows[3]
	}
	require.Equal(t, 14, stale())
	assert.True(t, r.purge(false, 1))
	assert.Equal(t, 7, stale())
	assert.True(t, r.purge(false, 1), "the last row of each table was a whole batch of 1")
	assert.Equal(t, 0, stale())
	assert.False(t, r.purge(false, 1), "no table gave a whole batch")
	assert.Equal(t, 7, r.rowsByGeneration()[1])
}

func TestPurgeOfEverythingRemovesEveryGenerationOfTheTenantOnly(t *testing.T) {
	r := newStoreRig(t)
	other := newStoreRig(t)
	r.setState(1, nil)
	other.setState(1, nil)
	r.seedGenerations(1, 2)
	other.seedGenerations(1)

	r.purge(true, 1000)

	assert.Empty(t, r.rowsByGeneration())
	assert.Equal(t, map[int32]int{1: 7}, other.rowsByGeneration())
}

// PgBouncer's transaction mode sends every statement over the extended protocol with no prepared statement, so a list
// of ids has to travel as text and be cast in the statement (LLD §6.1 item 1).
func TestEveryCommandWithAListOfIDsAppliesThroughAPoolInPgBouncerMode(t *testing.T) {
	r := newStoreRig(t)
	bouncer := testDatabase
	bouncer.PGBouncerMode = true
	pool, err := openPool(t, postgres.RoleWorker, postgres.PoolSpec{Name: "worker_bouncer", Role: postgres.RoleWorker, TenantScoped: true}, bouncer)
	require.NoError(t, err)
	r.store = rmstore.New(pool)
	r.tx = postgres.NewTransactor(pool, port.NopMetrics{})

	tender, stage, dept, alice, bob := newID(), newID(), newID(), newID(), newID()
	task := readmodel.Task{TaskID: newID(), TenderID: tender, StageID: stage, NodeKey: "prep", DepartmentID: dept, AssigneeUserIDs: []uuid.UUID{alice, bob}}
	empty := readmodel.Task{TaskID: newID(), TenderID: tender, StageID: stage, NodeKey: "prep", DepartmentID: dept, AssigneeUserIDs: []uuid.UUID{}}
	deliverable := newID()

	r.apply(1,
		readmodel.TenderDepartments{TenderID: tender, Seq: 1, Version: 1, SharedDepartmentIDs: []uuid.UUID{dept, alice}},
		readmodel.TenderDepartments{TenderID: tender, Seq: 2, Version: 2, SharedDepartmentIDs: []uuid.UUID{}},
		readmodel.Deliverable{
			DeliverableID: deliverable, TenderID: tender, StageID: stage, DeliverableKey: "k", OwningDepartmentID: dept,
			ContributingDepartmentIDs: []uuid.UUID{alice, bob}, State: "in_preparation", PrepareNodeKey: sptr("prep"), RecordVersion: 1, OccurredAt: t0, Seq: 1,
		},
		readmodel.TaskCreated{Task: task, DueAt: &t1},
		readmodel.TaskClaimed{Task: task, ClaimedBy: alice},
		readmodel.TaskLeadFilled{Task: task, LeadUserID: bob},
		readmodel.TaskReassigned{Task: task, OldUserID: &alice, NewUserID: bob},
		readmodel.TaskEnded{Task: task, Reason: readmodel.EndCompleted, At: t2},
		readmodel.TaskCreated{Task: empty},
	)

	var shared, contributing []uuid.UUID
	r.queryArgs(`SELECT shared_department_ids FROM rm_tender WHERE tenant_id = $1 AND tender_id = $2`, []any{tender}, &shared)
	assert.Empty(t, shared, "the second event replaced the list whole")
	r.queryArgs(`SELECT contributing_department_ids FROM rm_deliverable WHERE tenant_id = $1 AND deliverable_id = $2`, []any{deliverable}, &contributing)
	assert.Equal(t, []uuid.UUID{alice, bob}, contributing)
	assert.Equal(t, []uuid.UUID{bob}, r.task(task.TaskID).Assignees, "the reassignment replaced alice with bob in the list the creation stored")
	assert.Empty(t, r.task(empty.TaskID).Assignees)
}

func TestStoreRefusesACommandItDoesNotKnow(t *testing.T) {
	r := newStoreRig(t)

	err := r.tx.RunInTenantTx(context.Background(), r.tenant, func(ctx context.Context) error {
		return r.store.Apply(ctx, r.tenant, 1, nil)
	})

	assert.ErrorContains(t, err, "unknown command")
}

// inOpenTx starts a transaction on its own connection, reports that connection's backend, applies cmd, closes applied,
// and once release closes applies then and commits. A rerun of the transaction, as after a deadlock, is an error.
func (r *storeRig) inOpenTx(cmd readmodel.Command, release <-chan struct{}, then ...readmodel.Command) (backend <-chan int, applied <-chan struct{}, done <-chan error) {
	pids, ok, finished := make(chan int, 1), make(chan struct{}), make(chan error, 1)
	runs := 0
	go func() {
		finished <- r.tx.RunInTenantTx(context.Background(), r.tenant, func(ctx context.Context) error {
			if runs++; runs > 1 {
				return errors.New("the transaction was rerun")
			}
			var pid int
			if err := postgres.Exec(ctx, r.pool, func(db postgres.DBTX) error {
				return db.QueryRow(ctx, `SELECT pg_backend_pid()`).Scan(&pid)
			}); err != nil {
				return err
			}
			pids <- pid
			if err := r.store.Apply(ctx, r.tenant, 1, cmd); err != nil {
				return err
			}
			close(ok)
			select {
			case <-release:
			case <-r.t.Context().Done(): // a failed assertion ends the test, which must not leave the transaction open
			}
			for _, c := range then {
				if err := r.store.Apply(ctx, r.tenant, 1, c); err != nil {
					return err
				}
			}
			return nil
		})
	}()
	return pids, ok, finished
}

// overlap holds a transaction open after first, runs second (and alongside) in another one until it waits for the
// first or has applied, then lets the first apply then and commit. It reports whether the second waited.
func (r *storeRig) overlap(first, second readmodel.Command, alongside, then []readmodel.Command) (waited bool) {
	r.t.Helper()
	t := r.t
	release, open := make(chan struct{}), make(chan struct{})
	close(open)
	firstPID, firstApplied, firstDone := r.inOpenTx(first, release, then...)
	holder := waitFor(t, firstPID, "the first transaction")
	waitFor(t, firstApplied, "the first command")
	secondPID, secondApplied, secondDone := r.inOpenTx(second, open, alongside...)
	waiter := waitFor(t, secondPID, "the second transaction")

	stat := admin(t)
	require.Eventually(t, func() bool {
		select {
		case <-secondApplied:
			return true
		default:
		}
		err := stat.QueryRow(context.Background(), `SELECT $1::int = ANY(pg_blocking_pids($2::int))`, holder, waiter).Scan(&waited)
		return err == nil && waited
	}, 60*time.Second, 10*time.Millisecond)
	close(release)
	require.NoError(t, waitFor(t, firstDone, "the first commit"))
	require.NoError(t, waitFor(t, secondDone, "the second commit"))
	return waited
}

func TestATaskAndItsDeliverableInFlightTogetherEndUpLinked(t *testing.T) {
	for name, taskFirst := range map[string]bool{"task first": true, "deliverable first": false} {
		t.Run(name, func(t *testing.T) {
			r := newStoreRig(t)
			tender, stage, dept, taskID, deliverable := newID(), newID(), newID(), newID(), newID()
			var first, second readmodel.Command = readmodel.TaskCreated{Task: readmodel.Task{
				TaskID: taskID, TenderID: tender, StageID: stage, NodeKey: "prep", DepartmentID: dept, AssigneeUserIDs: []uuid.UUID{},
			}}, readmodel.Deliverable{
				DeliverableID: deliverable, TenderID: tender, StageID: stage, DeliverableKey: "k", OwningDepartmentID: dept,
				ContributingDepartmentIDs: []uuid.UUID{}, State: "in_preparation", PrepareNodeKey: sptr("prep"),
				RecordVersion: 1, OccurredAt: t0, Seq: 1,
			}
			if !taskFirst {
				first, second = second, first
			}

			waited := r.overlap(first, second, nil, nil)

			assert.Equal(t, &deliverable, r.task(taskID).Deliver)
			assert.True(t, waited, "the second command ran while the first transaction was open")
		})
	}
}

// A rebuild page writes a Tender's row and only later, in the same transaction, a command of the Tender that an event
// transaction also serialises on.
func TestARebuildPageAndAnEventOfOneTenderDoNotDeadlock(t *testing.T) {
	r := newStoreRig(t)
	tender := newID()
	state := readmodel.TenderState{TenderID: tender, Seq: 1, State: "received", StateChangedAt: t0}
	restricted := readmodel.TenderRestricted{TenderID: tender}

	waited := r.overlap(state, restricted, []readmodel.Command{state}, []readmodel.Command{restricted})

	assert.True(t, waited, "the event ran while the page was open")
}

func TestARestrictionAndAnOutcomeInFlightTogetherLeaveTheOutcomeRestricted(t *testing.T) {
	for name, restrictionFirst := range map[string]bool{"restriction first": true, "outcome first": false} {
		t.Run(name, func(t *testing.T) {
			r := newStoreRig(t)
			tender := newID()
			var first, second readmodel.Command = readmodel.TenderRestricted{TenderID: tender}, readmodel.Outcome{
				OutcomeID: newID(), TenderID: tender, FinalState: "won", ClosedOn: t0, BidCostByCategory: map[string]string{},
				Competitors: []readmodel.Competitor{}, RecordVersion: 1, Seq: 1,
			}
			if !restrictionFirst {
				first, second = second, first
			}
			release, open := make(chan struct{}), make(chan struct{})
			close(open)
			firstPID, firstApplied, firstDone := r.inOpenTx(first, release)
			holder := waitFor(t, firstPID, "the first transaction")
			waitFor(t, firstApplied, "the first command")
			secondPID, secondApplied, secondDone := r.inOpenTx(second, open)
			waiter := waitFor(t, secondPID, "the second transaction")

			// The second command either waits for the first transaction or runs to its end while the first is open.
			stat, waited := admin(t), false
			require.Eventually(t, func() bool {
				select {
				case <-secondApplied:
					return true
				default:
				}
				err := stat.QueryRow(context.Background(), `SELECT $1::int = ANY(pg_blocking_pids($2::int))`, holder, waiter).Scan(&waited)
				return err == nil && waited
			}, 60*time.Second, 10*time.Millisecond)
			close(release)
			require.NoError(t, waitFor(t, firstDone, "the first commit"))
			require.NoError(t, waitFor(t, secondDone, "the second commit"))

			var restricted bool
			r.queryArgs(`SELECT restricted FROM rm_outcome WHERE tenant_id = $1 AND tender_id = $2`, []any{tender}, &restricted)
			assert.True(t, restricted)
			assert.True(t, waited, "the second command ran while the first transaction was open")
		})
	}
}
