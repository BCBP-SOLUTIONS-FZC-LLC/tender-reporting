package view

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/identity"
	domain "github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/view"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

func at(day int) *time.Time {
	v := time.Date(2026, 12, day, 9, 0, 0, 0, time.UTC)
	return &v
}

func taskID(n int) uuid.UUID {
	return uuid.MustParse("00000000-0000-0000-0000-" + strconv.Itoa(1_000_000_000_000 + n)[1:])
}

func engineTask(n int, status string, due *time.Time) port.ReaderTask {
	return port.ReaderTask{ID: taskID(n), NodeKey: "node-" + strconv.Itoa(n), DepartmentID: deptID, Status: status, DueAt: due}
}

func mapped(n int, tender uuid.UUID, restricted bool) port.MappedTask {
	return port.MappedTask{TaskID: taskID(n), TenderID: tender, Restricted: restricted}
}

// engineReads sets the pages the engine answers for the reader, one list per status in call order.
func (r *rig) engineReads(status string, pages ...port.ReaderTaskPage) {
	for i := range pages {
		cursor := ""
		if i > 0 {
			cursor = strconv.Itoa(i)
		}
		page := pages[i]
		if i < len(pages)-1 {
			page.NextCursor = strconv.Itoa(i + 1)
		}
		r.engine.EXPECT().ReaderTasks(gomock.Any(), gomock.Any(), status, cursor).DoAndReturn(
			func(_ context.Context, id identity.Identity, _, _ string) (port.ReaderTaskPage, error) {
				r.outside()
				assert.Equal(r.t, userID, id.UserID, "the engine is asked as the reader")
				return page, nil
			})
	}
}

func ownRequest() domain.WorkloadRequest { return domain.WorkloadRequest{Limit: 50} }

func TestTheReadersOwnTasksAreTheEnginesOpenTasksMappedThroughTheReadModelAndSorted(t *testing.T) {
	r := newRig(t)
	r.seeded()
	tender, other := uuid.New(), uuid.New()
	deliverable := uuid.New()
	r.engineReads("READY", port.ReaderTaskPage{Items: []port.ReaderTask{engineTask(1, "READY", at(20)), engineTask(2, "READY", nil)}})
	r.engineReads("IN_PROGRESS", port.ReaderTaskPage{Items: []port.ReaderTask{engineTask(3, "IN_PROGRESS", at(10)), engineTask(4, "IN_PROGRESS", at(20))}})
	r.store.EXPECT().MappedTasks(gomock.Any(), tenantID, generaton, gomock.Any()).DoAndReturn(
		func(_ context.Context, _ uuid.UUID, _ int32, ids []uuid.UUID) ([]port.MappedTask, error) {
			assert.ElementsMatch(t, []uuid.UUID{taskID(1), taskID(2), taskID(3), taskID(4)}, ids)
			return []port.MappedTask{
				{TaskID: taskID(1), TenderID: tender, DeliverableID: &deliverable}, mapped(2, tender, false), mapped(3, other, false),
			}, nil // task 4 is no task of a Tender the read model holds
		})

	page, err := r.svc.Workload(member(nil), ownRequest())

	require.NoError(t, err)
	assert.Equal(t, applied, page.AsOf)
	assert.False(t, page.Truncated)
	assert.Nil(t, page.NextCursor)
	require.Len(t, page.Items, 3)
	assert.Equal(t, []uuid.UUID{taskID(3), taskID(1), taskID(2)}, []uuid.UUID{page.Items[0].TaskID, page.Items[1].TaskID, page.Items[2].TaskID}, "due date, none last")
	first := page.Items[1]
	assert.Equal(t, tender, first.TenderID)
	assert.Equal(t, deliverable, *first.DeliverableID)
	assert.Equal(t, "node-1", first.NodeKey)
	assert.Equal(t, deptID, first.DepartmentID)
	assert.Equal(t, "READY", *first.Status)
	assert.Equal(t, *at(20), *first.DueAt)
	assert.Nil(t, first.Holders, "a reader's own list carries no holders")
	assert.Equal(t, other, page.Items[0].TenderID)
}

func TestTheEngineIsReadPageByPageForEachStatusAndATaskSeenInBothStatusesCountsOnce(t *testing.T) {
	r := newRig(t)
	r.seeded()
	tender := uuid.New()
	r.engineReads("READY",
		port.ReaderTaskPage{Items: []port.ReaderTask{engineTask(1, "READY", at(1))}},
		port.ReaderTaskPage{Items: []port.ReaderTask{engineTask(2, "READY", at(2))}},
		port.ReaderTaskPage{Items: nil})
	r.engineReads("IN_PROGRESS", port.ReaderTaskPage{Items: []port.ReaderTask{engineTask(2, "IN_PROGRESS", at(2))}})
	r.store.EXPECT().MappedTasks(gomock.Any(), tenantID, generaton, gomock.Any()).DoAndReturn(
		func(_ context.Context, _ uuid.UUID, _ int32, ids []uuid.UUID) ([]port.MappedTask, error) {
			assert.ElementsMatch(t, []uuid.UUID{taskID(1), taskID(2)}, ids)
			return []port.MappedTask{mapped(1, tender, false), mapped(2, tender, false)}, nil
		})

	page, err := r.svc.Workload(member(nil), ownRequest())

	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	assert.Equal(t, "IN_PROGRESS", *page.Items[1].Status, "the later read of a task that moved on stands")
}

func TestAReaderWithNoTasksGetsAnEmptyPageWithoutAskingTheReadModelForTasks(t *testing.T) {
	r := newRig(t)
	r.seeded()
	r.engineReads("READY", port.ReaderTaskPage{})
	r.engineReads("IN_PROGRESS", port.ReaderTaskPage{})

	page, err := r.svc.Workload(member(nil), ownRequest())

	require.NoError(t, err)
	assert.NotNil(t, page.Items)
	assert.Empty(t, page.Items)
	assert.Equal(t, applied, page.AsOf)
	assert.False(t, page.Truncated)
}

func TestARestrictedTendersTaskIsLeftOutWithoutAGrantAndTheCheckRunsOutsideTheTransaction(t *testing.T) {
	r := newRig(t)
	r.seeded()
	plain, hidden, shown := uuid.New(), uuid.New(), uuid.New()
	r.engineReads("READY", port.ReaderTaskPage{Items: []port.ReaderTask{engineTask(1, "READY", at(1)), engineTask(2, "READY", at(2)), engineTask(3, "READY", at(3))}})
	r.engineReads("IN_PROGRESS", port.ReaderTaskPage{})
	r.store.EXPECT().MappedTasks(gomock.Any(), tenantID, generaton, gomock.Any()).Return(
		[]port.MappedTask{mapped(1, plain, false), mapped(2, hidden, true), mapped(3, shown, true)}, nil)
	r.acl.EXPECT().GrantedTenders(gomock.Any(), tenantID, userID, gomock.Any()).DoAndReturn(
		func(_ context.Context, _, _ uuid.UUID, batch []uuid.UUID) ([]uuid.UUID, error) {
			r.outside()
			assert.ElementsMatch(t, []uuid.UUID{hidden, shown}, batch, "each restricted Tender is asked once")
			return []uuid.UUID{shown}, nil
		})

	page, err := r.svc.Workload(member(nil), ownRequest())

	require.NoError(t, err)
	require.Len(t, page.Items, 2)
	assert.Equal(t, []uuid.UUID{taskID(1), taskID(3)}, []uuid.UUID{page.Items[0].TaskID, page.Items[1].TaskID})
}

func TestAFailedGrantCheckShowsNothingRestrictedAndAnswersUnavailable(t *testing.T) {
	r := newRig(t)
	r.seeded()
	r.engineReads("READY", port.ReaderTaskPage{Items: []port.ReaderTask{engineTask(1, "READY", at(1))}})
	r.engineReads("IN_PROGRESS", port.ReaderTaskPage{})
	r.store.EXPECT().MappedTasks(gomock.Any(), tenantID, generaton, gomock.Any()).Return([]port.MappedTask{mapped(1, uuid.New(), true)}, nil)
	r.acl.EXPECT().GrantedTenders(gomock.Any(), tenantID, userID, gomock.Any()).Return(nil, errcode.New(errcode.TenderACLUnavailable, ""))

	_, err := r.svc.Workload(member(nil), ownRequest())

	assert.Equal(t, errcode.TenderACLUnavailable, codeOf(t, err))
}

func TestAnEngineThatDoesNotAnswerIsWorkflowEngineUnavailableOnBothStatuses(t *testing.T) {
	r := newRig(t)
	r.seeded()
	r.engine.EXPECT().ReaderTasks(gomock.Any(), gomock.Any(), "READY", "").Return(port.ReaderTaskPage{}, errcode.New(errcode.WorkflowEngineUnavailable, ""))

	_, err := r.svc.Workload(member(nil), ownRequest())
	assert.Equal(t, errcode.WorkflowEngineUnavailable, codeOf(t, err))

	r = newRig(t)
	r.seeded()
	r.engineReads("READY", port.ReaderTaskPage{})
	r.engine.EXPECT().ReaderTasks(gomock.Any(), gomock.Any(), "IN_PROGRESS", "").Return(port.ReaderTaskPage{}, errcode.New(errcode.WorkflowEngineUnavailable, ""))
	_, err = r.svc.Workload(member(nil), ownRequest())
	assert.Equal(t, errcode.WorkflowEngineUnavailable, codeOf(t, err))
}

func TestEngineReadsThatExceedTheirOverallBudgetAreWorkflowEngineUnavailable(t *testing.T) {
	r := newRig(t)
	r.seeded()
	r.svc = New(Deps{Tx: r.tx, States: r.states, Store: r.store, ACL: r.acl, Departments: r.depts, Engine: r.engine, EngineBudget: time.Millisecond})
	r.engine.EXPECT().ReaderTasks(gomock.Any(), gomock.Any(), "READY", "").DoAndReturn(
		func(ctx context.Context, _ identity.Identity, _, _ string) (port.ReaderTaskPage, error) {
			<-ctx.Done()
			return port.ReaderTaskPage{}, ctx.Err()
		})

	_, err := r.svc.Workload(member(nil), ownRequest())

	assert.Equal(t, errcode.WorkflowEngineUnavailable, codeOf(t, err))
}

func TestAReadModelFailureAfterTheEngineAnsweredIsPassedOn(t *testing.T) {
	r := newRig(t)
	r.seeded()
	r.engineReads("READY", port.ReaderTaskPage{Items: []port.ReaderTask{engineTask(1, "READY", at(1))}})
	r.engineReads("IN_PROGRESS", port.ReaderTaskPage{})
	r.store.EXPECT().MappedTasks(gomock.Any(), tenantID, generaton, gomock.Any()).Return(nil, errBang)

	_, err := r.svc.Workload(member(nil), ownRequest())

	assert.ErrorIs(t, err, errBang)
}

func TestMoreThanFiveHundredTasksAfterTheFilterIsTruncatedAndPagedByOffset(t *testing.T) {
	r := newRig(t)
	r.seeded()
	tender := uuid.New()
	var items []port.ReaderTask
	var maps []port.MappedTask
	for i := 1; i <= 520; i++ {
		items = append(items, engineTask(i, "READY", at(1)))
		maps = append(maps, mapped(i, tender, false))
	}
	// The engine answers the 520 tasks in pages of at most 100.
	var pages []port.ReaderTaskPage
	for chunk := range 6 {
		pages = append(pages, port.ReaderTaskPage{Items: items[chunk*100 : min((chunk+1)*100, len(items))]})
	}
	r.engineReads("READY", pages...)
	r.engineReads("IN_PROGRESS", port.ReaderTaskPage{})
	r.store.EXPECT().MappedTasks(gomock.Any(), tenantID, generaton, gomock.Any()).Return(maps, nil)

	req := domain.WorkloadRequest{Offset: 450, Limit: 100}
	page, err := r.svc.Workload(member(nil), req)

	require.NoError(t, err)
	assert.True(t, page.Truncated)
	require.Len(t, page.Items, 50, "the list ends at the 500th task")
	assert.Equal(t, taskID(451), page.Items[0].TaskID)
	assert.Nil(t, page.NextCursor)
}

func TestAnEngineThatKeepsOfferingPagesIsReadToACapAndTheAnswerIsTruncated(t *testing.T) {
	r := newRig(t)
	r.seeded()
	r.engine.EXPECT().ReaderTasks(gomock.Any(), gomock.Any(), "READY", gomock.Any()).DoAndReturn(
		func(context.Context, identity.Identity, string, string) (port.ReaderTaskPage, error) {
			return port.ReaderTaskPage{NextCursor: "again"}, nil
		}).Times(maxEnginePages)
	r.engineReads("IN_PROGRESS", port.ReaderTaskPage{})

	page, err := r.svc.Workload(member(nil), ownRequest())

	require.NoError(t, err)
	assert.True(t, page.Truncated, "more tasks were left unread")
	assert.Empty(t, page.Items)
}

func TestADepartmentIsReadOnlyByItsApproversATenderAdminOrATenantAdmin(t *testing.T) {
	allowed := map[string]context.Context{
		"approver":     member(map[uuid.UUID]identity.Level{deptID: identity.LevelApprover}),
		"tender admin": admin(),
		"tenant admin": reader([]string{identity.RoleTenantAdmin}, nil),
		"tenant owner": reader([]string{identity.RoleTenantOwner}, nil),
	}
	for name, ctx := range allowed {
		r := newRig(t)
		r.seeded()
		r.store.EXPECT().DepartmentRestrictedTenders(gomock.Any(), tenantID, generaton, deptID).Return(nil, nil)
		r.store.EXPECT().DepartmentTasks(gomock.Any(), tenantID, generaton, deptID, gomock.Any(), domain.MaxItems+1).Return(nil, nil)

		_, err := r.svc.Workload(ctx, domain.WorkloadRequest{Department: &deptID, Limit: 50})

		assert.NoError(t, err, name)
	}

	refused := map[string]context.Context{
		"reviewer":                  member(map[uuid.UUID]identity.Level{deptID: identity.LevelReviewer}),
		"preparator":                member(map[uuid.UUID]identity.Level{deptID: identity.LevelPreparator}),
		"approver of another":       member(map[uuid.UUID]identity.Level{uuid.New(): identity.LevelApprover}),
		"member of no department":   member(nil),
		"role of another standing":  reader([]string{"tender_user"}, map[uuid.UUID]identity.Level{deptID: identity.LevelReviewer}),
		"someone with neither role": reader(nil, nil),
	}
	for name, ctx := range refused {
		r := newRig(t)

		_, err := r.svc.Workload(ctx, domain.WorkloadRequest{Department: &deptID, Limit: 50})

		assert.Equal(t, errcode.RoleInsufficient, codeOf(t, err), name)
	}
}

func TestADepartmentsListComesFromTheReadModelAloneWhileTheEngineIsDown(t *testing.T) {
	r := newRig(t)
	r.seeded()
	tender, deliverable := uuid.New(), uuid.New()
	lead := uuid.New()
	rows := []domain.WorkloadItem{{
		TaskID: taskID(1), TenderID: tender, DeliverableID: &deliverable, NodeKey: "prep", DepartmentID: deptID, DueAt: at(3),
		Holders: &domain.Holders{AssigneeUserIDs: []uuid.UUID{lead}, LeadUserID: &lead},
	}}
	r.store.EXPECT().DepartmentRestrictedTenders(gomock.Any(), tenantID, generaton, deptID).Return(nil, nil)
	r.store.EXPECT().DepartmentTasks(gomock.Any(), tenantID, generaton, deptID, gomock.Any(), domain.MaxItems+1).DoAndReturn(
		func(_ context.Context, _ uuid.UUID, _ int32, _ uuid.UUID, granted []uuid.UUID, _ int) ([]domain.WorkloadItem, error) {
			assert.Empty(t, granted)
			assert.NotNil(t, granted, "an empty list, never nil, hides every restricted Tender")
			return rows, nil
		})

	page, err := r.svc.Workload(admin(), domain.WorkloadRequest{Department: &deptID, Limit: 50})

	require.NoError(t, err)
	assert.Equal(t, rows, page.Items)
	assert.Nil(t, page.Items[0].Status)
	assert.Equal(t, 1, r.snaps, "with no restricted Tender one transaction reads it all")
}

func TestADepartmentsRestrictedTendersAreFilteredByTheReadersGrantsInASecondRead(t *testing.T) {
	r := newRig(t)
	r.seeded()
	hidden, shown := uuid.New(), uuid.New()
	r.store.EXPECT().DepartmentRestrictedTenders(gomock.Any(), tenantID, generaton, deptID).Return([]uuid.UUID{hidden, shown}, nil)
	r.acl.EXPECT().GrantedTenders(gomock.Any(), tenantID, userID, []uuid.UUID{hidden, shown}).DoAndReturn(
		func(context.Context, uuid.UUID, uuid.UUID, []uuid.UUID) ([]uuid.UUID, error) {
			r.outside()
			return []uuid.UUID{shown}, nil
		})
	r.store.EXPECT().DepartmentTasks(gomock.Any(), tenantID, generaton, deptID, []uuid.UUID{shown}, domain.MaxItems+1).Return(nil, nil)

	page, err := r.svc.Workload(admin(), domain.WorkloadRequest{Department: &deptID, Limit: 50})

	require.NoError(t, err)
	assert.Empty(t, page.Items)
	assert.Equal(t, 2, r.snaps)
}

func TestADepartmentsListKeepsFiveHundredTasksReportsTruncationAndPagesByOffset(t *testing.T) {
	r := newRig(t)
	r.seeded()
	rows := make([]domain.WorkloadItem, domain.MaxItems+1)
	for i := range rows {
		rows[i] = domain.WorkloadItem{TaskID: taskID(i + 1), NodeKey: strconv.Itoa(i)}
	}
	r.store.EXPECT().DepartmentRestrictedTenders(gomock.Any(), tenantID, generaton, deptID).Return(nil, nil).Times(2)
	r.store.EXPECT().DepartmentTasks(gomock.Any(), tenantID, generaton, deptID, gomock.Any(), domain.MaxItems+1).Return(rows, nil).Times(2)

	first, err := r.svc.Workload(admin(), domain.WorkloadRequest{Department: &deptID, Limit: 100})
	require.NoError(t, err)
	assert.True(t, first.Truncated)
	require.NotNil(t, first.NextCursor)
	assert.Equal(t, "0", first.Items[0].NodeKey)

	req, err := domain.ParseWorkloadRequest(map[string][]string{"cursor": {*first.NextCursor}, "limit": {"100"}, "department_id": {deptID.String()}})
	require.NoError(t, err)
	second, err := r.svc.Workload(admin(), req)
	require.NoError(t, err)
	assert.Equal(t, "100", second.Items[0].NodeKey)
	assert.Len(t, second.Items, 100)
}

func TestADepartmentReadFailsWhereverTheStoreDoes(t *testing.T) {
	r := newRig(t)
	r.seeded()
	r.store.EXPECT().DepartmentRestrictedTenders(gomock.Any(), tenantID, generaton, deptID).Return(nil, errBang)
	_, err := r.svc.Workload(admin(), domain.WorkloadRequest{Department: &deptID, Limit: 50})
	assert.ErrorIs(t, err, errBang)

	r = newRig(t)
	r.seeded()
	r.store.EXPECT().DepartmentRestrictedTenders(gomock.Any(), tenantID, generaton, deptID).Return(nil, nil)
	r.store.EXPECT().DepartmentTasks(gomock.Any(), tenantID, generaton, deptID, gomock.Any(), domain.MaxItems+1).Return(nil, errBang)
	_, err = r.svc.Workload(admin(), domain.WorkloadRequest{Department: &deptID, Limit: 50})
	assert.ErrorIs(t, err, errBang)

	r = newRig(t)
	r.seeded()
	r.store.EXPECT().DepartmentRestrictedTenders(gomock.Any(), tenantID, generaton, deptID).Return([]uuid.UUID{uuid.New()}, nil)
	r.acl.EXPECT().GrantedTenders(gomock.Any(), tenantID, userID, gomock.Any()).Return([]uuid.UUID{}, nil)
	r.store.EXPECT().DepartmentTasks(gomock.Any(), tenantID, generaton, deptID, gomock.Any(), domain.MaxItems+1).Return(nil, errBang)
	_, err = r.svc.Workload(admin(), domain.WorkloadRequest{Department: &deptID, Limit: 50})
	assert.ErrorIs(t, err, errBang)
}
