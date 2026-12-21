package engine

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

var (
	tenant = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000f1")
	tender = uuid.MustParse("0198c0a2-0000-7000-8000-000000000001")
	stage  = uuid.MustParse("0198c0a2-0000-7000-8000-000000000010")
	user   = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000b1")
)

func serve(t *testing.T, status int, body string, seen *http.Request) *Tasks {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			*seen = *r.Clone(r.Context())
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return NewTasks(peer.New("workflow-engine", srv.URL, nil), 10*time.Second)
}

// recorder keeps the dependency metric's calls.
type recorder struct {
	port.NopMetrics
	calls []string
}

func (r *recorder) DependencyRequest(dependency, operation, outcome string, _ time.Duration) {
	r.calls = append(r.calls, dependency+"/"+operation+"/"+outcome)
}

func TestOpenTasksRecordsItsCallOnTheDependencyMetric(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"items":[],"next_cursor":null}`))
	}))
	defer srv.Close()
	rec := &recorder{}
	tasks := NewTasks(peer.New("workflow-engine", srv.URL, nil).WithMetrics(rec), 10*time.Second)

	_, err := tasks.OpenTasks(t.Context(), tenant, "READY", "")

	require.NoError(t, err)
	assert.Equal(t, []string{"workflow-engine/task_list/success"}, rec.calls)
}

func TestOpenTasksReadsOnePageOfOneStatusAsTheSystemCaller(t *testing.T) {
	var seen http.Request
	body := `{"items":[{"id":"` + uuid.NewString() + `","subject_id":"` + tender.String() + `","business_key":"` + stage.String() + `","node_key":"prep",
		"department_id":"` + uuid.NewString() + `","status":"READY","due_at":null,"assignments":[{"user_id":"` + user.String() + `","is_lead":true}]}],"next_cursor":"c2"}`
	tasks := serve(t, 200, body, &seen)

	page, err := tasks.OpenTasks(t.Context(), tenant, "READY", "c1")

	require.NoError(t, err)
	assert.Equal(t, "/api/v1/internal/tasks", seen.URL.Path)
	query := seen.URL.Query()
	assert.Equal(t, tenant.String(), query.Get("tenant_id"))
	assert.Equal(t, "READY", query.Get("status"))
	assert.Equal(t, "100", query.Get("limit"))
	assert.Equal(t, "c1", query.Get("cursor"))
	assert.Equal(t, "iam-system", seen.Header.Get("x-user-id"))
	require.Len(t, page.Items, 1)
	assert.Equal(t, tender.String(), page.Items[0].SubjectID)
	assert.Equal(t, stage.String(), page.Items[0].BusinessKey)
	require.Len(t, page.Items[0].Assignments, 1)
	assert.True(t, page.Items[0].Assignments[0].IsLead)
	assert.Equal(t, "c2", page.NextCursor)
}

func TestOpenTasksOfTheLastPageSendsNoCursorAndEndsWithNone(t *testing.T) {
	var seen http.Request
	tasks := serve(t, 200, `{"items":[]}`, &seen)

	page, err := tasks.OpenTasks(t.Context(), tenant, "IN_PROGRESS", "")

	require.NoError(t, err)
	assert.False(t, seen.URL.Query().Has("cursor"))
	assert.Empty(t, page.Items)
	assert.Empty(t, page.NextCursor)
}

func TestOpenTasksKeepsThePeersRefusalAndItsOutage(t *testing.T) {
	_, err := serve(t, 403, `{"errorCode":"CALLER_NOT_ADMITTED"}`, nil).OpenTasks(t.Context(), tenant, "READY", "")
	var se *peer.StatusError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "CALLER_NOT_ADMITTED", se.Code)

	tasks := NewTasks(peer.New("workflow-engine", "http://127.0.0.1:1", nil), 10*time.Second)
	_, err = tasks.OpenTasks(t.Context(), tenant, "READY", "")
	assert.ErrorIs(t, err, peer.ErrUnavailable)
}

var reader = identity.Identity{
	TenantID: tenant, UserID: user, Roles: []string{"tender_user"}, Departments: map[uuid.UUID]identity.Level{stage: identity.LevelReviewer},
}

func TestReaderTasksReadsOnePageOfTheReadersOwnTasksWithTheReadersIdentity(t *testing.T) {
	var seen http.Request
	taskID, dept := uuid.New(), uuid.New()
	body := `{"items":[{"id":"` + taskID.String() + `","workflow_instance_id":"` + uuid.NewString() + `","node_key":"prep","department_id":"` + dept.String() + `",
		"status":"IN_PROGRESS","due_at":"2026-12-24T15:30:00+05:30","assignee_count":1,"assignments":[]}],"next_cursor":"c2"}`
	tasks := serve(t, 200, body, &seen)

	page, err := tasks.ReaderTasks(t.Context(), reader, "IN_PROGRESS", "c1")

	require.NoError(t, err)
	assert.Equal(t, "/api/v1/tasks", seen.URL.Path)
	query := seen.URL.Query()
	assert.Equal(t, user.String(), query.Get("assignee_user_id"))
	assert.Equal(t, "IN_PROGRESS", query.Get("status"))
	assert.Equal(t, "100", query.Get("limit"))
	assert.Equal(t, "c1", query.Get("cursor"))
	assert.False(t, query.Has("tenant_id"), "the tenant travels in x-tenant-id")
	assert.Equal(t, user.String(), seen.Header.Get("x-user-id"))
	assert.Equal(t, tenant.String(), seen.Header.Get("x-tenant-id"))
	assert.Equal(t, "tender_user", seen.Header.Get("x-tenant-roles"))
	assert.Equal(t, stage.String()+":reviewer", seen.Header.Get("x-departments"))
	require.Len(t, page.Items, 1)
	assert.Equal(t, port.ReaderTask{ID: taskID, NodeKey: "prep", DepartmentID: dept, Status: "IN_PROGRESS", DueAt: page.Items[0].DueAt}, page.Items[0])
	assert.Equal(t, time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC), *page.Items[0].DueAt, "the due date is answered in UTC")
	assert.Equal(t, "c2", page.NextCursor)
}

func TestReaderTasksOfTheLastPageSendsNoCursorAndEndsWithNone(t *testing.T) {
	var seen http.Request
	tasks := serve(t, 200, `{"items":[],"next_cursor":null}`, &seen)

	page, err := tasks.ReaderTasks(t.Context(), reader, "READY", "")

	require.NoError(t, err)
	assert.False(t, seen.URL.Query().Has("cursor"))
	assert.Empty(t, page.Items)
	assert.Empty(t, page.NextCursor)
}

func TestReaderTasksRecordsItsCallOnTheDependencyMetric(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer srv.Close()
	rec := &recorder{}
	tasks := NewTasks(peer.New("workflow-engine", srv.URL, nil).WithMetrics(rec), 10*time.Second)

	_, err := tasks.ReaderTasks(t.Context(), reader, "READY", "")

	require.NoError(t, err)
	assert.Equal(t, []string{"workflow-engine/reader_task_list/success"}, rec.calls)
}

func TestReaderTasksRetriesOnceAndAnswersUnavailableForAServerErrorOrNoAnswer(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()

	_, err := NewTasks(peer.New("workflow-engine", srv.URL, nil), 10*time.Second).ReaderTasks(t.Context(), reader, "READY", "")
	assert.Equal(t, errcode.WorkflowEngineUnavailable, codeOf(t, err))
	assert.Equal(t, 2, calls, "one retry")

	_, err = NewTasks(peer.New("workflow-engine", "http://127.0.0.1:1", nil), 10*time.Second).ReaderTasks(t.Context(), reader, "READY", "")
	assert.Equal(t, errcode.WorkflowEngineUnavailable, codeOf(t, err))
}

func TestReaderTasksTakesAnyOtherRefusalForOurOwnFaultAndNeverRetriesIt(t *testing.T) {
	var calls int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusForbidden)
	}))
	defer srv.Close()
	_, err := NewTasks(peer.New("workflow-engine", srv.URL, nil), 10*time.Second).ReaderTasks(t.Context(), reader, "READY", "")
	assert.Equal(t, errcode.InternalError, codeOf(t, err))
	assert.Equal(t, 1, calls)

	_, err = serve(t, 200, `{"items":"nope"}`, nil).ReaderTasks(t.Context(), reader, "READY", "")
	assert.Equal(t, errcode.InternalError, codeOf(t, err), "an answer we cannot read")
}

func codeOf(t *testing.T, err error) errcode.Code {
	t.Helper()
	e, ok := errcode.As(err)
	require.True(t, ok, "%v", err)
	return e.Code
}
