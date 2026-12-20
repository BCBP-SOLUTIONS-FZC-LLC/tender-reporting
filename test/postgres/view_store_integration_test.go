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
	viewstore "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/postgres/view"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/readmodel"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

// viewRig seeds one tenant of its own through the worker pool and reads it through the app pool, as the API does.
type viewRig struct {
	*storeRig
	views *viewstore.Store
	read  *postgres.Transactor
}

func newViewRig(t *testing.T) *viewRig {
	t.Helper()
	pool := appPool(t)
	return &viewRig{storeRig: newStoreRig(t), views: viewstore.New(pool), read: postgres.NewTransactor(pool, port.NopMetrics{})}
}

func (r *viewRig) inSnapshot(fn func(ctx context.Context)) {
	r.t.Helper()
	require.NoError(r.t, r.read.RunInSnapshot(context.Background(), r.tenant, func(ctx context.Context) error { fn(ctx); return nil }))
}

var (
	longAgo   = time.Date(2001, 1, 1, 9, 0, 0, 0, time.UTC)
	farFuture = time.Date(2100, 1, 1, 9, 0, 0, 0, time.UTC)
)

type deliverableSpec struct {
	key          *string
	owner        uuid.UUID
	contributors []uuid.UUID
	state        string
	due          *time.Time
	ownerUser    *uuid.UUID
}

// deliverable seeds a Deliverable of a Tender's Stage whose prepare node is "prep".
func (r *viewRig) deliverable(generation int32, tender, stage uuid.UUID, spec deliverableSpec) uuid.UUID {
	r.t.Helper()
	id := newID()
	if spec.state == "" {
		spec.state = "in_progress"
	}
	if spec.contributors == nil {
		spec.contributors = []uuid.UUID{}
	}
	r.apply(generation, readmodel.Deliverable{
		DeliverableID: id, TenderID: tender, StageID: stage, DeliverableKey: deref(spec.key), OwningDepartmentID: spec.owner,
		ContributingDepartmentIDs: spec.contributors, State: spec.state, PrepareNodeKey: sptr("prep"), OwnerUserID: spec.ownerUser,
		DueAt: spec.due, RecordVersion: 1, OccurredAt: t0, Seq: 1,
	})
	return id
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// task seeds an open task of the Tender's Stage on the "prep" node.
func (r *viewRig) task(generation int32, tender, stage, dept uuid.UUID, due *time.Time, holders ...uuid.UUID) readmodel.Task {
	r.t.Helper()
	if holders == nil {
		holders = []uuid.UUID{}
	}
	task := readmodel.Task{TaskID: newID(), TenderID: tender, StageID: stage, NodeKey: "prep", DepartmentID: dept, AssigneeUserIDs: holders}
	r.apply(generation, readmodel.TaskCreated{Task: task, DueAt: due})
	return task
}

func (r *viewRig) end(generation int32, task readmodel.Task) {
	r.t.Helper()
	r.apply(generation, readmodel.TaskEnded{Task: task, Reason: readmodel.EndCompleted, At: t1})
}

func (r *viewRig) tender(generation int32, restricted bool, shared ...uuid.UUID) uuid.UUID {
	r.t.Helper()
	id := newID()
	if shared == nil {
		shared = []uuid.UUID{}
	}
	r.apply(generation,
		readmodel.TenderState{TenderID: id, Seq: 1, State: "active", StateChangedAt: t0},
		readmodel.TenderDepartments{TenderID: id, Seq: 1, Version: 1, SharedDepartmentIDs: shared})
	if restricted {
		r.apply(generation, readmodel.TenderRestricted{TenderID: id})
	}
	return id
}

func (r *viewRig) standing(tender, user uuid.UUID, departments ...uuid.UUID) (got port.TenderStanding) {
	r.t.Helper()
	r.inSnapshot(func(ctx context.Context) {
		var err error
		got, err = r.views.TenderStanding(ctx, r.tenant, current, tender, user, departments)
		require.NoError(r.t, err)
	})
	return got
}

func TestStandingFollowsTheReadersDepartmentsAndOpenTasksOnTheTender(t *testing.T) {
	r := newViewRig(t)
	owner, contributor, shared, other := newID(), newID(), newID(), newID()
	alice, bob := newID(), newID()
	stage := newID()
	tender := r.tender(current, false, shared)
	r.deliverable(current, tender, stage, deliverableSpec{key: sptr("a"), owner: owner, contributors: []uuid.UUID{contributor}})
	r.deliverable(current, tender, stage, deliverableSpec{key: sptr("b"), owner: other, state: "abandoned", contributors: []uuid.UUID{other}})
	held := r.task(current, tender, stage, other, nil, alice)
	r.end(current, r.task(current, tender, stage, other, nil, bob))

	assert.Equal(t, port.TenderStanding{Found: true, ByDepartment: true}, r.standing(tender, newID(), owner), "the owning department")
	assert.Equal(t, port.TenderStanding{Found: true, ByDepartment: true}, r.standing(tender, newID(), contributor), "a contributing department")
	assert.Equal(t, port.TenderStanding{Found: true, ByDepartment: true}, r.standing(tender, newID(), newID(), shared), "a shared department, one of several")
	assert.Equal(t, port.TenderStanding{Found: true}, r.standing(tender, newID(), other), "a department of an abandoned Deliverable only")
	assert.Equal(t, port.TenderStanding{Found: true}, r.standing(tender, newID()), "no department at all")
	assert.Equal(t, port.TenderStanding{Found: true, ByOpenTask: true}, r.standing(tender, alice), "an open task of the Tender")
	assert.Equal(t, port.TenderStanding{Found: true}, r.standing(tender, bob), "an ended task gives nothing")
	assert.Equal(t, port.TenderStanding{}, r.standing(newID(), alice, owner), "an unknown Tender")

	r.apply(current, readmodel.TaskClaimed{Task: held, ClaimedBy: bob})
	assert.True(t, r.standing(tender, bob).ByOpenTask, "the lead of an open task holds it")
}

func TestStandingReadsTheCurrentGenerationAndNamesARestrictedTender(t *testing.T) {
	r := newViewRig(t)
	owner, stage := newID(), newID()
	restricted := r.tender(current, true)
	r.deliverable(current, restricted, stage, deliverableSpec{key: sptr("a"), owner: owner})
	old := r.tender(current-1, false)
	r.deliverable(current-1, old, stage, deliverableSpec{key: sptr("a"), owner: owner})

	assert.Equal(t, port.TenderStanding{Found: true, Restricted: true, ByDepartment: true}, r.standing(restricted, newID(), owner))
	assert.False(t, r.standing(old, newID(), owner).Found, "a row of another generation is not read")
}

func TestProgressListsEveryDeliverableByKeyWithItsHolderSectionsAndOverdueFlag(t *testing.T) {
	r := newViewRig(t)
	dept, contributor, stage := newID(), newID(), newID()
	alice, bob, lead := newID(), newID(), newID()
	tender := r.tender(current, false)
	other := r.tender(current, false)

	open := r.deliverable(current, tender, stage, deliverableSpec{key: sptr("b-scope"), owner: dept, contributors: []uuid.UUID{contributor}, due: &longAgo, ownerUser: &alice})
	approved := r.deliverable(current, tender, stage, deliverableSpec{key: sptr("a-price"), owner: dept, state: "approved", due: &longAgo})
	abandoned := r.deliverable(current, tender, stage, deliverableSpec{key: sptr("c-annex"), owner: dept, state: "abandoned", due: &longAgo})
	future := r.deliverable(current, tender, stage, deliverableSpec{key: sptr("d-plan"), owner: dept, due: &farFuture})
	undated := r.deliverable(current, tender, stage, deliverableSpec{key: sptr("e-misc"), owner: dept})
	// An abandonment that arrived before its Deliverable's own event leaves the key empty in the database.
	keyless := newID()
	r.apply(current, readmodel.DeliverableAbandoned{DeliverableID: keyless, TenderID: tender, StageID: stage, OwningDepartmentID: dept, OccurredAt: t0, Seq: 1})
	blank := r.deliverable(current, tender, stage, deliverableSpec{key: sptr(""), owner: dept})
	r.deliverable(current, other, stage, deliverableSpec{key: sptr("z-other"), owner: dept})
	r.deliverable(current-1, tender, stage, deliverableSpec{key: sptr("old"), owner: dept})

	// The first Deliverable has two open tasks and an ended one; the nearer due date holds it.
	soon, later := time.Date(2100, 2, 1, 9, 0, 0, 0, time.UTC), time.Date(2100, 3, 1, 9, 0, 0, 0, time.UTC)
	r.task(current, tender, stage, dept, &later, bob)
	nearer := r.task(current, tender, stage, dept, &soon, alice, lead)
	r.apply(current, readmodel.TaskClaimed{Task: nearer, ClaimedBy: lead})
	r.end(current, r.task(current, tender, stage, dept, &longAgo, bob))
	s1, s2 := newID(), newID()
	r.apply(current,
		readmodel.Section{SectionID: s1, TenderID: tender, DeliverableID: open, SectionState: "drafted", OccurredAt: t0, Seq: 1},
		readmodel.Section{SectionID: s2, TenderID: tender, DeliverableID: open, SectionState: "approved", OccurredAt: t0, Seq: 1},
		readmodel.Section{SectionID: newID(), TenderID: tender, DeliverableID: newID(), SectionState: "orphan", OccurredAt: t0, Seq: 1})

	var got []string
	byID := map[uuid.UUID]int{}
	r.inSnapshot(func(ctx context.Context) {
		rows, err := r.views.Progress(ctx, r.tenant, current, tender)
		require.NoError(t, err)
		for i, d := range rows {
			byID[d.DeliverableID] = i
			got = append(got, deref(d.DeliverableKey))
		}
		require.Len(t, rows, 7)

		first := rows[byID[open]]
		assert.True(t, first.Overdue)
		assert.Equal(t, dept, *first.OwningDepartmentID)
		assert.Equal(t, []uuid.UUID{contributor}, first.ContributingDepartmentIDs)
		assert.Equal(t, alice, *first.OwnerUserID)
		assert.True(t, first.DueAt.Equal(longAgo))
		require.NotNil(t, first.Holder)
		assert.Equal(t, lead, *first.Holder.LeadUserID)
		assert.ElementsMatch(t, []uuid.UUID{alice, lead}, first.Holder.AssigneeUserIDs)
		assert.True(t, first.StepDueAt.Equal(soon))
		assert.Equal(t, time.UTC, first.DueAt.Location(), "times are answered in UTC whatever the host's zone")
		assert.Equal(t, time.UTC, first.StepDueAt.Location())
		require.Len(t, first.Sections, 2)
		assert.ElementsMatch(t, []uuid.UUID{s1, s2}, []uuid.UUID{first.Sections[0].SectionID, first.Sections[1].SectionID})
		assert.Less(t, first.Sections[0].SectionID.String(), first.Sections[1].SectionID.String(), "sections by id")

		assert.False(t, rows[byID[approved]].Overdue, "an approved Deliverable is never overdue")
		assert.False(t, rows[byID[abandoned]].Overdue, "an abandoned one neither")
		assert.False(t, rows[byID[future]].Overdue)
		assert.False(t, rows[byID[undated]].Overdue, "no due date, never overdue")
		assert.Nil(t, rows[byID[undated]].DueAt)
		assert.Nil(t, rows[byID[undated]].Holder, "no open task, no holder")
		assert.Nil(t, rows[byID[undated]].StepDueAt)
		assert.NotNil(t, rows[byID[undated]].Sections, "no Sections is an empty list")
		assert.Empty(t, rows[byID[undated]].Sections)
		assert.Nil(t, rows[byID[keyless]].DeliverableKey)
		assert.Empty(t, rows[byID[blank]].Sections)
		assert.Equal(t, "abandoned", rows[byID[keyless]].State)
		assert.Empty(t, rows[byID[future]].ContributingDepartmentIDs)
		assert.NotNil(t, rows[byID[future]].ContributingDepartmentIDs)
	})
	assert.Equal(t, []string{"a-price", "b-scope", "c-annex", "d-plan", "e-misc", "", ""}, got, "by key, a Deliverable with none or an empty one last")
}

func TestAHolderWithoutALeadHasNoLeadAndATaskWithoutADueDateHasNoStepDate(t *testing.T) {
	r := newViewRig(t)
	dept, stage, alice := newID(), newID(), newID()
	tender := r.tender(current, false)
	id := r.deliverable(current, tender, stage, deliverableSpec{key: sptr("a"), owner: dept})
	r.task(current, tender, stage, dept, nil, alice)

	r.inSnapshot(func(ctx context.Context) {
		rows, err := r.views.Progress(ctx, r.tenant, current, tender)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.Equal(t, id, rows[0].DeliverableID)
		require.NotNil(t, rows[0].Holder)
		assert.Nil(t, rows[0].Holder.LeadUserID)
		assert.Equal(t, []uuid.UUID{alice}, rows[0].Holder.AssigneeUserIDs)
		assert.Nil(t, rows[0].StepDueAt)
	})
}

func TestAProgressViewOfATenderWithNoDeliverableIsEmptyNotNull(t *testing.T) {
	r := newViewRig(t)

	r.inSnapshot(func(ctx context.Context) {
		rows, err := r.views.Progress(ctx, r.tenant, current, r.tender(current, false))
		require.NoError(t, err)
		assert.NotNil(t, rows)
		assert.Empty(t, rows)
	})
}

func TestMappedTasksGiveTheTenderAndDeliverableOfTheTasksTheReadModelHolds(t *testing.T) {
	r := newViewRig(t)
	dept, stage := newID(), newID()
	plain, hidden := r.tender(current, false), r.tender(current, true)
	del := r.deliverable(current, plain, stage, deliverableSpec{key: sptr("a"), owner: dept})
	mapped := r.task(current, plain, stage, dept, nil)
	stageStep := r.task(current, plain, newID(), dept, nil)
	inHidden := r.task(current, hidden, stage, dept, nil)
	noTender := r.task(current, newID(), stage, dept, nil)
	oldGeneration := r.task(current-1, plain, stage, dept, nil)
	ended := r.task(current, plain, stage, dept, nil)
	r.end(current, ended)

	var got map[uuid.UUID]port.MappedTask
	r.inSnapshot(func(ctx context.Context) {
		rows, err := r.views.MappedTasks(ctx, r.tenant, current, []uuid.UUID{
			mapped.TaskID, stageStep.TaskID, inHidden.TaskID, noTender.TaskID, oldGeneration.TaskID, ended.TaskID, newID(),
		})
		require.NoError(t, err)
		got = map[uuid.UUID]port.MappedTask{}
		for _, m := range rows {
			got[m.TaskID] = m
		}
	})

	require.Len(t, got, 4, "a task with no row, no Tender in the read model or only in another generation is absent")
	assert.Equal(t, port.MappedTask{TaskID: mapped.TaskID, TenderID: plain, DeliverableID: &del}, got[mapped.TaskID])
	assert.Nil(t, got[stageStep.TaskID].DeliverableID, "a Stage step has no Deliverable")
	assert.True(t, got[inHidden.TaskID].Restricted)
	assert.Contains(t, got, ended.TaskID, "the engine decides what is open")
}

func TestMappedTasksOfNoIDsAreNone(t *testing.T) {
	r := newViewRig(t)

	r.inSnapshot(func(ctx context.Context) {
		rows, err := r.views.MappedTasks(ctx, r.tenant, current, nil)
		require.NoError(t, err)
		assert.Empty(t, rows)
	})
}

func TestADepartmentsTasksAreItsOpenTasksOfTendersTheReadModelHoldsByDueDateThenID(t *testing.T) {
	r := newViewRig(t)
	dept, elsewhere, stage, alice := newID(), newID(), newID(), newID()
	plain, hidden, granted := r.tender(current, false), r.tender(current, true), r.tender(current, true)
	del := r.deliverable(current, plain, stage, deliverableSpec{key: sptr("a"), owner: dept})
	soon, later := time.Date(2100, 2, 1, 9, 0, 0, 0, time.UTC), time.Date(2100, 3, 1, 9, 0, 0, 0, time.UTC)

	none := r.task(current, plain, stage, dept, nil)
	lateTask := r.task(current, plain, newID(), dept, &later)
	soonTask := r.task(current, plain, stage, dept, &soon, alice)
	r.apply(current, readmodel.TaskClaimed{Task: soonTask, ClaimedBy: alice})
	inGranted := r.task(current, granted, stage, dept, &later)
	r.task(current, hidden, stage, dept, &soon)
	r.task(current, newID(), stage, dept, &soon)
	r.task(current, plain, stage, elsewhere, &soon)
	r.end(current, r.task(current, plain, stage, dept, &soon))
	r.task(current-1, plain, stage, dept, &soon)

	read := func(granted []uuid.UUID, limit int) (out []uuid.UUID, items []string) {
		r.inSnapshot(func(ctx context.Context) {
			rows, err := r.views.DepartmentTasks(ctx, r.tenant, current, dept, granted, limit)
			require.NoError(t, err)
			for _, i := range rows {
				out = append(out, i.TaskID)
			}
			if len(rows) > 0 {
				first := rows[0]
				assert.Equal(t, plain, first.TenderID)
				assert.Equal(t, del, *first.DeliverableID)
				assert.Equal(t, "prep", first.NodeKey)
				assert.Equal(t, dept, first.DepartmentID)
				assert.True(t, first.DueAt.Equal(soon))
				assert.Equal(t, time.UTC, first.DueAt.Location())
				assert.Nil(t, first.Status, "the read model does not know the engine's status")
				require.NotNil(t, first.Holders)
				assert.Equal(t, []uuid.UUID{alice}, first.AssigneeUserIDs)
				assert.Equal(t, alice, *first.LeadUserID)
			}
		})
		return out, items
	}

	ids, _ := read(nil, 10)
	assert.Equal(t, []uuid.UUID{soonTask.TaskID, lateTask.TaskID, none.TaskID}, ids, "no grant hides the restricted Tenders; the task with no due date is last")

	ids, _ = read([]uuid.UUID{granted}, 10)
	assert.Len(t, ids, 4)
	assert.Contains(t, ids, inGranted.TaskID, "a grant brings a restricted Tender's task back")

	ids, _ = read(nil, 2)
	assert.Equal(t, []uuid.UUID{soonTask.TaskID, lateTask.TaskID}, ids, "the limit cuts the ordered list")
}

func TestATaskWithNoHoldersInADepartmentsListHasAnEmptyHolderListAndNoLead(t *testing.T) {
	r := newViewRig(t)
	dept, stage := newID(), newID()
	tender := r.tender(current, false)
	r.task(current, tender, stage, dept, nil)

	r.inSnapshot(func(ctx context.Context) {
		rows, err := r.views.DepartmentTasks(ctx, r.tenant, current, dept, nil, 10)
		require.NoError(t, err)
		require.Len(t, rows, 1)
		assert.NotNil(t, rows[0].AssigneeUserIDs)
		assert.Empty(t, rows[0].AssigneeUserIDs)
		assert.Nil(t, rows[0].LeadUserID)
		assert.Nil(t, rows[0].DeliverableID)
	})
}

func TestADepartmentsRestrictedTendersAreThoseOfItsOpenTasksOnly(t *testing.T) {
	r := newViewRig(t)
	dept, elsewhere, stage := newID(), newID(), newID()
	plain, hidden, onlyEnded, onlyElsewhere := r.tender(current, false), r.tender(current, true), r.tender(current, true), r.tender(current, true)
	r.task(current, plain, stage, dept, nil)
	r.task(current, hidden, stage, dept, nil)
	r.task(current, hidden, stage, dept, nil)
	r.end(current, r.task(current, onlyEnded, stage, dept, nil))
	r.task(current, onlyElsewhere, stage, elsewhere, nil)

	r.inSnapshot(func(ctx context.Context) {
		got, err := r.views.DepartmentRestrictedTenders(ctx, r.tenant, current, dept)
		require.NoError(t, err)
		assert.Equal(t, []uuid.UUID{hidden}, got, "each restricted Tender once")
	})
}

func TestEveryViewQueryRunsThroughAPoolInPgBouncerMode(t *testing.T) {
	r := newViewRig(t)
	bouncer := testDatabase
	bouncer.PGBouncerMode = true
	pool, err := openPool(t, postgres.RoleApp, postgres.PoolSpec{Name: "app_bouncer", Role: postgres.RoleApp, TenantScoped: true}, bouncer)
	require.NoError(t, err)
	store, tx := viewstore.New(pool), postgres.NewTransactor(pool, port.NopMetrics{})
	someone := newID()

	require.NoError(t, tx.RunInSnapshot(context.Background(), r.tenant, func(ctx context.Context) error {
		for name, call := range map[string]func() error{
			"standing": func() error {
				_, err := store.TenderStanding(ctx, r.tenant, current, someone, someone, []uuid.UUID{someone, someone})
				return err
			},
			"progress": func() error { _, err := store.Progress(ctx, r.tenant, current, someone); return err },
			"mapped": func() error {
				_, err := store.MappedTasks(ctx, r.tenant, current, []uuid.UUID{someone, someone})
				return err
			},
			"restricted": func() error {
				_, err := store.DepartmentRestrictedTenders(ctx, r.tenant, current, someone)
				return err
			},
			"tasks": func() error {
				_, err := store.DepartmentTasks(ctx, r.tenant, current, someone, []uuid.UUID{someone, someone}, 5)
				return err
			},
		} {
			assert.NoError(t, call(), name)
		}
		return nil
	}))
}

func TestEveryViewQueryReturnsTheDatabaseErrorOfACancelledRequest(t *testing.T) {
	r := newViewRig(t)
	someone := newID()

	r.inSnapshot(func(ctx context.Context) {
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		for name, call := range map[string]func() error{
			"standing": func() error {
				_, err := r.views.TenderStanding(ctx, r.tenant, current, someone, someone, nil)
				return err
			},
			"progress": func() error { _, err := r.views.Progress(ctx, r.tenant, current, someone); return err },
			"mapped":   func() error { _, err := r.views.MappedTasks(ctx, r.tenant, current, []uuid.UUID{someone}); return err },
			"restricted": func() error {
				_, err := r.views.DepartmentRestrictedTenders(ctx, r.tenant, current, someone)
				return err
			},
			"tasks": func() error { _, err := r.views.DepartmentTasks(ctx, r.tenant, current, someone, nil, 5); return err },
		} {
			assert.ErrorIs(t, call(), context.Canceled, name)
		}
	})
}
