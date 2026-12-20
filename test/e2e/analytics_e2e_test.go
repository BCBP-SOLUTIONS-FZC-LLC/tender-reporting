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

// seedReports gives a tenant a seeded read model with three Tenders in each of the figures the six reports read, so no
// group falls under the suppression floor, and one restricted Tender. It writes as the owner role, since no worker runs.
func seedReports(t *testing.T, tenant, restricted uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, e2eSuite.adminDSN)
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	exec := func(sql string, args ...any) {
		_, err := conn.Exec(ctx, sql, append([]any{tenant}, args...)...)
		require.NoError(t, err, sql)
	}
	exec(`INSERT INTO tenant_state (tenant_id, current_generation, seeded_at, last_applied_at) VALUES ($1, 1, now(), now())`)
	for _, value := range []string{"10.00", "20.00", "30.00"} {
		exec(`INSERT INTO rm_tender (tenant_id, generation, tender_id, state, estimated_value, estimated_value_currency, sector)
			VALUES ($1, 1, $2, 'active', $3, 'USD', 'energy')`, uuid.New(), value)
	}
	exec(`INSERT INTO rm_tender (tenant_id, generation, tender_id, state, estimated_value, estimated_value_currency, sector, restricted)
		VALUES ($1, 1, $2, 'active', 5.00, 'USD', 'energy', true)`, restricted)
	for i, final := range []string{"won", "won", "won", "lost", "lost", "lost"} {
		reason := any(nil)
		if final == "lost" {
			reason = "price"
		}
		exec(`INSERT INTO rm_outcome (tenant_id, generation, outcome_id, tender_id, final_state, sector, currency, reason_category,
				awarded_value, bid_cost_amount, bid_cost_hours, bid_cost_currency, bid_cost_by_category, submitted_at, closed_on,
				competitors, record_version, seq)
			VALUES ($1, 1, $2, $3, $4, 'energy', 'USD', $5, 100.00, 50.00, 2.00, 'USD', '{"travel":"50.00"}', '2026-03-01T10:00:00Z',
				'2026-03-02', '[{"name":"Acme","price":"90.00"}]', 1, $6)`, uuid.New(), uuid.New(), final, reason, i+1)
	}
	exec(`INSERT INTO rm_outcome (tenant_id, generation, outcome_id, tender_id, final_state, sector, currency, awarded_value, submitted_at,
			closed_on, restricted, record_version, seq)
		VALUES ($1, 1, $2, $3, 'won', 'energy', 'USD', 7000.00, '2026-03-01T10:00:00Z', '2026-03-02', true, 1, 9)`, uuid.New(), restricted)
}

func reader(tenant uuid.UUID, roles string, departments ...string) map[string]string {
	h := map[string]string{"x-tenant-id": tenant.String(), "x-user-id": uuid.NewString(), "x-tenant-roles": roles}
	if len(departments) > 0 {
		h["x-departments"] = departments[0]
	}
	return h
}

func report(t *testing.T, base, path string, headers map[string]string) (int, map[string]any) {
	t.Helper()
	status, _, body := get(t, base+"/api/v1/analytics/"+path, headers)
	var out map[string]any
	require.NoError(t, json.Unmarshal(body, &out), string(body))
	return status, out
}

func TestTheSixReportsAnswerAReadModelAndCountARestrictedTenderOnlyForAReaderWithAGrant(t *testing.T) {
	tenant, restricted := uuid.New(), uuid.New()
	seedReports(t, tenant, restricted)
	server := startProcess(t, "server", serviceEnv())
	base := server.baseURL(t, "http")
	waitReady(t, server, base)
	admin := reader(tenant, "tender_admin")
	period := "?from=2026-01-01&to=2026-06-30"

	status, out := report(t, base, "pipeline", admin)
	require.Equal(t, http.StatusOK, status, out)
	assert.Equal(t, "pipeline", out["report"])
	groups := out["groups"].([]any)
	require.Len(t, groups, 1)
	assert.EqualValues(t, 3, groups[0].(map[string]any)["count"], "the restricted Tender is left out of a reader with no grant")

	status, out = report(t, base, "hit-rate"+period, admin)
	require.Equal(t, http.StatusOK, status, out)
	hit := out["groups"].([]any)[0].(map[string]any)
	assert.EqualValues(t, 6, hit["submitted"])
	assert.EqualValues(t, 3, hit["won"])
	assert.EqualValues(t, 3, hit["lost"])
	assert.EqualValues(t, 0.5, hit["rate"])

	status, out = report(t, base, "awarded-value"+period+"&by=sector", admin)
	require.Equal(t, http.StatusOK, status, out)
	assert.Equal(t, "energy", out["groups"].([]any)[0].(map[string]any)["sector"])

	for _, name := range []string{"bid-cost" + period, "outcome-reasons" + period, "competitors" + period} {
		status, out = report(t, base, name, admin)
		assert.Equal(t, http.StatusOK, status, name)
		assert.NotEmpty(t, out["groups"], name)
	}
	assert.Contains(t, e2eSuite.peers.checkedTenders(), restricted, "the restricted Tender was put to the ACL Service")

	e2eSuite.peers.grant(restricted)
	_, out = report(t, base, "pipeline", admin)
	assert.EqualValues(t, 4, out["groups"].([]any)[0].(map[string]any)["count"], "a view grant brings the restricted Tender back")

	assert.Equal(t, 0, server.terminate(t), server.out.String())
}

func TestAContractsMemberReadsAReportAndAnyoneElseIsRefused(t *testing.T) {
	tenant, restricted := uuid.New(), uuid.New()
	seedReports(t, tenant, restricted)
	server := startProcess(t, "server", serviceEnv())
	base := server.baseURL(t, "http")
	waitReady(t, server, base)

	status, _ := report(t, base, "pipeline", reader(tenant, "member", contractsDepartment.String()+":reviewer"))
	assert.Equal(t, http.StatusOK, status)

	status, out := report(t, base, "pipeline", reader(tenant, "member", uuid.NewString()+":approver"))
	assert.Equal(t, http.StatusForbidden, status)
	assert.Equal(t, "ROLE_INSUFFICIENT", out["errorCode"])

	assert.Equal(t, 0, server.terminate(t), server.out.String())
}

func TestAReportOfATenantNotSeededAnswersSeedingWithRetryAfter(t *testing.T) {
	server := startProcess(t, "server", serviceEnv())
	base := server.baseURL(t, "http")
	waitReady(t, server, base)
	tenant := uuid.New()

	status, headers, body := get(t, base+"/api/v1/analytics/pipeline", reader(tenant, "tender_admin"))

	assert.Equal(t, http.StatusServiceUnavailable, status, string(body))
	assert.Equal(t, "30", headers.Get("Retry-After"))
	assert.Contains(t, string(body), "READ_MODEL_SEEDING")
	assert.Equal(t, 0, server.terminate(t), server.out.String())
}
