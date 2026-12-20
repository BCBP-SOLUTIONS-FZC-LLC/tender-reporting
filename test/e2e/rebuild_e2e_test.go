//go:build e2e

package e2e_test

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	operatorCert  = "URI=spiffe://cluster.local/ns/ops/sa/operator"
	departureCert = "URI=spiffe://cluster.local/ns/tender-app/sa/tender-departure"
)

func meshCall(t *testing.T, method, url, cert string, tenant uuid.UUID) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, url, strings.NewReader(""))
	require.NoError(t, err)
	req.Header.Set("x-user-id", "iam-system")
	req.Header.Set("x-tenant-roles", "iam-system")
	req.Header.Set("x-tenant-id", tenant.String())
	req.Header.Set("x-forwarded-client-cert", cert)
	resp, err := httpClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}

func count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), e2eSuite.adminDSN)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	var n int
	require.NoError(t, conn.QueryRow(context.Background(), sql, args...).Scan(&n))
	return n
}

// forgetTenantState removes the tenant's row, as the owner role, so its pending request is claimed by no one.
func forgetTenantState(t *testing.T, tenant uuid.UUID) {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), e2eSuite.adminDSN)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.Background()) }()
	_, err = conn.Exec(context.Background(), `DELETE FROM tenant_state WHERE tenant_id = $1`, tenant)
	require.NoError(t, err)
}

func TestARequestedRebuildIsClaimedFilledFlippedAndTheReadModelCanThenBeDeleted(t *testing.T) {
	tenant, tender, stage, task := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	e2eSuite.peers.script(tenant, rebuildScript{tender: tender, stage: stage, task: task, asOf: time.Now().UTC().Add(-time.Minute).Truncate(time.Second)})
	env := serviceEnv()
	env["REBUILD_POLL_SECONDS"] = "1"
	server := startProcess(t, "server", env)
	worker := startProcess(t, "worker", env)
	base := server.baseURL(t, "http") + "/api/v1/internal/tenants/" + tenant.String()
	_ = worker.baseURL(t, "http")
	waitReady(t, server, server.baseURL(t, "http"))

	status, body := meshCall(t, http.MethodPost, base+"/rebuild", operatorCert, tenant)
	require.Equal(t, http.StatusAccepted, status, body)
	assert.JSONEq(t, `{"next_generation":2}`, body)

	assert.True(t, eventually(t, `SELECT 1 FROM tenant_state WHERE tenant_id = $1 AND current_generation = 2 AND rebuilding_generation IS NULL AND rebuild_lease_until IS NULL AND seeded_at IS NOT NULL`, tenant), "the runner flipped the generation\n"+worker.out.String())
	assert.Equal(t, 1, count(t, `SELECT count(*) FROM rm_tender WHERE tenant_id = $1 AND generation = 2 AND tender_id = $2`, tenant, tender), "the export's Tender")
	assert.Equal(t, 1, count(t, `SELECT count(*) FROM rm_task WHERE tenant_id = $1 AND generation = 2 AND task_id = $2 AND tender_id = $3 AND stage_id = $4`, tenant, task, tender, stage), "the engine's open task")

	status, body = meshCall(t, http.MethodGet, base+"/rebuild", operatorCert, tenant)
	require.Equal(t, http.StatusOK, status, body)
	assert.Contains(t, body, `"current_generation":2`)
	assert.Contains(t, body, `"rebuilding_generation":null`)

	status, body = meshCall(t, http.MethodDelete, base+"/read-model", operatorCert, tenant)
	assert.Equal(t, http.StatusForbidden, status, "the operator may not delete a read model: "+body)
	status, body = meshCall(t, http.MethodDelete, base+"/read-model", departureCert, tenant)
	require.Equal(t, http.StatusNoContent, status, body)
	assert.Zero(t, count(t, `SELECT count(*) FROM rm_tender WHERE tenant_id = $1`, tenant))
	assert.Zero(t, count(t, `SELECT count(*) FROM rm_task WHERE tenant_id = $1`, tenant))

	status, body = meshCall(t, http.MethodPost, base+"/rebuild", operatorCert, tenant)
	assert.Equal(t, http.StatusConflict, status, body)
	assert.Contains(t, body, "TENANT_DELETED")

	assert.Equal(t, 0, worker.terminate(t), worker.out.String())
	assert.Equal(t, 0, server.terminate(t), server.out.String())
}

func TestTheStatusOfATenantWithNoRebuildIsNotFound(t *testing.T) {
	tenant := uuid.New()
	server := startProcess(t, "server", serviceEnv())
	base := server.baseURL(t, "http")
	waitReady(t, server, base)

	status, body := meshCall(t, http.MethodGet, base+"/api/v1/internal/tenants/"+tenant.String()+"/rebuild", operatorCert, tenant)

	assert.Equal(t, http.StatusNotFound, status, body)
	assert.Contains(t, body, "TENANT_NOT_FOUND")
	assert.Equal(t, 0, server.terminate(t), server.out.String())
}
