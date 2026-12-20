//go:build e2e

package e2e_test

import (
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTheWorkloadViewReadsTheEngineForTheReaderAndTheReadModelForADepartment(t *testing.T) {
	s := seedViews(t)
	server := startProcess(t, "server", serviceEnv())
	base := server.baseURL(t, "http")
	waitReady(t, server, base)
	own := reader(s.tenant, "member")
	e2eSuite.peers.setReaderTasks(uuid.MustParse(own["x-user-id"]),
		engineTask(s.task, "READY", s.owning.String()), engineTask(uuid.New(), "IN_PROGRESS", s.owning.String()))
	workload := func(query string, headers map[string]string) (int, map[string]any) {
		status, _, out := getJSON(t, base+"/api/v1/workload"+query, headers)
		return status, out
	}

	status, out := workload("", own)
	require.Equal(t, http.StatusOK, status, out)
	items := out["items"].([]any)
	require.Len(t, items, 1, "the engine's other task is no task of a Tender in the read model")
	item := items[0].(map[string]any)
	assert.Equal(t, s.ordinary.String(), item["tender_id"])
	assert.Equal(t, "READY", item["status"])
	assert.NotNil(t, item["deliverable_id"])

	calls := e2eSuite.peers.readerCallCount()
	approver := reader(s.tenant, "member", s.owning.String()+":approver")
	status, out = workload("?department_id="+s.owning.String(), approver)
	require.Equal(t, http.StatusOK, status, out)
	items = out["items"].([]any)
	require.Len(t, items, 1, "the restricted Tender's task is left out without a grant")
	dept := items[0].(map[string]any)
	assert.Equal(t, s.task.String(), dept["task_id"])
	assert.Equal(t, []any{s.holder.String()}, dept["assignee_user_ids"])
	assert.Equal(t, s.holder.String(), dept["lead_user_id"])
	assert.Nil(t, dept["status"])
	assert.Equal(t, calls, e2eSuite.peers.readerCallCount(), "a department's list never calls the engine")

	status, out = workload("?department_id="+s.owning.String(), reader(s.tenant, "member", s.owning.String()+":reviewer"))
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "ROLE_INSUFFICIENT", out["errorCode"])
	status, _ = workload("?department_id="+s.owning.String(), reader(s.tenant, "tenant_owner"))
	assert.Equal(t, http.StatusOK, status)

	status, out = workload("?limit=0", own)
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "VALIDATION_FAILED", out["errorCode"])
	status, out = workload("?cursor=!", own)
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "INVALID_CURSOR", out["errorCode"])

	assert.Equal(t, 0, server.terminate(t), server.out.String())
}

func TestWithTheEngineDownTheWorkloadAnswers503WhileTheProgressViewADepartmentAndTheReportsStillAnswer(t *testing.T) {
	s := seedViews(t)
	server := startProcess(t, "server", serviceEnv())
	base := server.baseURL(t, "http")
	waitReady(t, server, base)
	e2eSuite.peers.setEngineDown(true)
	t.Cleanup(func() { e2eSuite.peers.setEngineDown(false) })

	status, _, out := getJSON(t, base+"/api/v1/workload", reader(s.tenant, "member"))
	assert.Equal(t, http.StatusServiceUnavailable, status)
	assert.Equal(t, "WORKFLOW_ENGINE_UNAVAILABLE", out["errorCode"])

	status, _, _ = getJSON(t, base+"/api/v1/tenders/"+s.ordinary.String()+"/progress", reader(s.tenant, "tender_admin"))
	assert.Equal(t, http.StatusOK, status)
	status, _, _ = getJSON(t, base+"/api/v1/workload?department_id="+s.owning.String(), reader(s.tenant, "tender_admin"))
	assert.Equal(t, http.StatusOK, status)
	status, _, _ = getJSON(t, base+"/api/v1/analytics/pipeline", reader(s.tenant, "tender_admin"))
	assert.Equal(t, http.StatusOK, status)

	assert.Equal(t, 0, server.terminate(t), server.out.String())
}
