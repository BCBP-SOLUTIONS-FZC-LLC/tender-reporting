package http

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/view"
)

type fakeWorkload struct {
	got []view.WorkloadRequest
	out view.WorkloadPage
	err error
}

func (f *fakeWorkload) Workload(_ context.Context, req view.WorkloadRequest) (view.WorkloadPage, error) {
	f.got = append(f.got, req)
	return f.out, f.err
}

func workloadRouter(t *testing.T, f *fakeWorkload) http.Handler {
	t.Helper()
	r, err := NewRouter(Config{
		Gin: testGin, AppEnv: "dev", RequestDeadline: 30 * time.Second, DB: okPing(), Callers: testCallers,
		Routes: BuiltRoutes(Services{Callers: testCallers, Workload: f}),
	})
	require.NoError(t, err)
	return r
}

func TestTheWorkloadRouteAnswersTheServicesPageAsJSON(t *testing.T) {
	task, tender := uuid.New(), uuid.New()
	status := "READY"
	f := &fakeWorkload{out: view.WorkloadPage{
		AsOf: time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC), Truncated: true,
		Items: []view.WorkloadItem{{TaskID: task, TenderID: tender, NodeKey: "prep", DepartmentID: tender, Status: &status}},
	}}

	w := send(workloadRouter(t, f), "GET", "/api/v1/workload", gatewayHeaders(uuid.New()))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"as_of":"2026-12-01T08:00:00Z","next_cursor":null,"truncated":true,"items":[{"task_id":"`+task.String()+`","tender_id":"`+tender.String()+`",
		"deliverable_id":null,"node_key":"prep","department_id":"`+tender.String()+`","status":"READY","due_at":null}]}`, w.Body.String())
	require.Len(t, f.got, 1)
	assert.Nil(t, f.got[0].Department)
	assert.Equal(t, view.DefaultLimit, f.got[0].Limit)
}

func TestTheWorkloadRouteParsesTheDepartmentAndTheLimit(t *testing.T) {
	dept := uuid.New()
	f := &fakeWorkload{}

	w := send(workloadRouter(t, f), "GET", "/api/v1/workload?department_id="+dept.String()+"&limit=10", gatewayHeaders(uuid.New()))

	require.Equal(t, http.StatusOK, w.Code)
	require.Len(t, f.got, 1)
	assert.Equal(t, dept, *f.got[0].Department)
	assert.Equal(t, 10, f.got[0].Limit)
}

func TestAWorkloadRequestTheRouteCannotTakeIsRefusedBeforeTheService(t *testing.T) {
	f := &fakeWorkload{}
	r := workloadRouter(t, f)
	headers := gatewayHeaders(uuid.New())

	for path, code := range map[string]string{
		"/api/v1/workload?limit=0":              "VALIDATION_FAILED",
		"/api/v1/workload?limit=101":            "VALIDATION_FAILED",
		"/api/v1/workload?department_id=nope":   "VALIDATION_FAILED",
		"/api/v1/workload?status=READY":         "VALIDATION_FAILED",
		"/api/v1/workload?cursor=not-a-cursor!": "INVALID_CURSOR",
	} {
		w := send(r, "GET", path, headers)

		assert.Equal(t, http.StatusBadRequest, w.Code, path)
		assert.Contains(t, w.Body.String(), `"errorCode":"`+code+`"`, path)
	}
	assert.Empty(t, f.got)
}

func TestAServiceRefusalOfTheWorkloadViewKeepsItsStatusAndCode(t *testing.T) {
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{errcode.New(errcode.RoleInsufficient, ""), http.StatusForbidden, "ROLE_INSUFFICIENT"},
		{errcode.New(errcode.WorkflowEngineUnavailable, ""), http.StatusServiceUnavailable, "WORKFLOW_ENGINE_UNAVAILABLE"},
		{errcode.New(errcode.TenantNotFound, ""), http.StatusNotFound, "TENANT_NOT_FOUND"},
	} {
		w := send(workloadRouter(t, &fakeWorkload{err: c.err}), "GET", "/api/v1/workload", gatewayHeaders(uuid.New()))

		assert.Equal(t, c.status, w.Code, c.code)
		assert.Contains(t, w.Body.String(), `"errorCode":"`+c.code+`"`)
	}
}
