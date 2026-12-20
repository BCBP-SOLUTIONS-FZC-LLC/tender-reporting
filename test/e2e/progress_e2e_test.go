//go:build e2e

package e2e_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// viewSeed is a tenant whose read model holds an ordinary Tender and a restricted one, each with a Deliverable that is
// overdue, a Section and an open task, and one open task of the ordinary Tender that the engine fake lists for a reader.
type viewSeed struct {
	tenant, ordinary, restricted uuid.UUID
	owning, other                uuid.UUID
	holder                       uuid.UUID
	task, restrictedTask         uuid.UUID
}

func seedViews(t *testing.T) viewSeed {
	t.Helper()
	s := viewSeed{
		tenant: uuid.New(), ordinary: uuid.New(), restricted: uuid.New(), owning: uuid.New(), other: uuid.New(),
		holder: uuid.New(), task: uuid.New(), restrictedTask: uuid.New(),
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, e2eSuite.adminDSN)
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	exec := func(sql string, args ...any) {
		_, err := conn.Exec(ctx, sql, append([]any{s.tenant}, args...)...)
		require.NoError(t, err, sql)
	}
	exec(`INSERT INTO tenant_state (tenant_id, current_generation, seeded_at, last_applied_at) VALUES ($1, 1, now(), now())`)
	stage := uuid.New()
	for _, tender := range []struct {
		id         uuid.UUID
		restricted bool
		task       uuid.UUID
	}{{s.ordinary, false, s.task}, {s.restricted, true, s.restrictedTask}} {
		exec(`INSERT INTO rm_tender (tenant_id, generation, tender_id, state, restricted) VALUES ($1, 1, $2, 'active', $3)`, tender.id, tender.restricted)
		deliverable := uuid.New()
		exec(`INSERT INTO rm_deliverable (tenant_id, generation, deliverable_id, tender_id, stage_id, deliverable_key, owning_department_id, state,
				due_at, prepare_node_key, record_version, occurred_at, seq)
			VALUES ($1, 1, $2, $3, $4, 'scope', $5, 'in_progress', '2001-01-01T09:00:00Z', 'prepare', 1, now(), 1)`, deliverable, tender.id, stage, s.owning)
		exec(`INSERT INTO rm_section (tenant_id, generation, section_id, tender_id, deliverable_id, section_state, occurred_at, seq)
			VALUES ($1, 1, $2, $3, $4, 'drafted', now(), 1)`, uuid.New(), tender.id, deliverable)
		exec(`INSERT INTO rm_task (tenant_id, generation, task_id, tender_id, stage_id, node_key, department_id, assignee_user_ids, lead_user_id,
				due_at, deliverable_id)
			VALUES ($1, 1, $2, $3, $4, 'prepare', $5, ARRAY[$6]::uuid[], $6, '2100-01-01T09:00:00Z', $7)`, tender.task, tender.id, stage, s.owning, s.holder, deliverable)
	}
	return s
}

func getJSON(t *testing.T, url string, headers map[string]string) (int, http.Header, map[string]any) {
	t.Helper()
	status, h, body := get(t, url, headers)
	var out map[string]any
	require.NoError(t, json.Unmarshal(body, &out), string(body))
	return status, h, out
}

func engineTask(id uuid.UUID, status, dept string) map[string]any {
	return map[string]any{
		"id": id, "workflow_instance_id": uuid.New(), "node_key": "prepare", "department_id": dept, "status": status,
		"due_at": "2100-01-01T09:00:00Z", "assignee_count": 1, "assignments": []any{},
	}
}

func TestAProgressViewShowsTheDeliverablesOfATenderToTheReadersWithStandingAndHidesARestrictedOne(t *testing.T) {
	s := seedViews(t)
	server := startProcess(t, "server", serviceEnv())
	base := server.baseURL(t, "http")
	waitReady(t, server, base)
	progress := func(tender uuid.UUID, headers map[string]string) (int, map[string]any) {
		status, _, out := getJSON(t, base+"/api/v1/tenders/"+tender.String()+"/progress", headers)
		return status, out
	}

	status, out := progress(s.ordinary, reader(s.tenant, "tender_admin"))
	require.Equal(t, http.StatusOK, status, out)
	deliverable := out["deliverables"].([]any)[0].(map[string]any)
	assert.Equal(t, "scope", deliverable["deliverable_key"])
	assert.Equal(t, true, deliverable["overdue"], "the due date of 2001 has passed")
	assert.Equal(t, s.holder.String(), deliverable["holder"].(map[string]any)["lead_user_id"])
	assert.Equal(t, "2100-01-01T09:00:00Z", deliverable["step_due_at"])
	assert.Len(t, deliverable["sections"], 1)

	status, _ = progress(s.ordinary, reader(s.tenant, "member", s.owning.String()+":preparator"))
	assert.Equal(t, http.StatusOK, status, "the owning department")
	status, _ = progress(s.ordinary, reader(s.tenant, "member", tenderBDDepartment.String()+":reviewer"))
	assert.Equal(t, http.StatusOK, status, "a Tender/BD member, through the Catalog")

	status, out = progress(s.ordinary, reader(s.tenant, "member", s.other.String()+":approver"))
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "TENDER_NOT_FOUND", out["errorCode"])
	status, out = progress(uuid.New(), reader(s.tenant, "tender_admin"))
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "TENDER_NOT_FOUND", out["errorCode"])
	status, out = progress(s.ordinary, reader(s.tenant, "tender_admin", "not-a-department"))
	assert.Equal(t, http.StatusOK, status, out)

	status, _ = progress(s.restricted, reader(s.tenant, "tender_admin"))
	assert.Equal(t, http.StatusNotFound, status, "a restricted Tender needs a grant, even for a Tender Admin")
	assert.Contains(t, e2eSuite.peers.checkedTenders(), s.restricted)
	e2eSuite.peers.grant(s.restricted)
	status, _ = progress(s.restricted, reader(s.tenant, "tender_admin"))
	assert.Equal(t, http.StatusOK, status, "a view grant brings it back")

	status, out = progress(uuid.New(), reader(uuid.New(), "tender_admin"))
	assert.Equal(t, http.StatusServiceUnavailable, status, "a tenant with no read model")
	assert.Equal(t, "READ_MODEL_SEEDING", out["errorCode"])

	assert.Equal(t, 0, server.terminate(t), server.out.String())
}
