package apispec

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEmbeddedContractsArePresent(t *testing.T) {
	assert.Contains(t, string(OpenAPI), "openapi:")
	assert.Contains(t, string(AsyncAPI), "asyncapi:")
}

func TestOperationsListsTheSixOperationsOfTheSpec(t *testing.T) {
	ops, err := Operations()
	require.NoError(t, err)

	assert.Equal(t, map[string]bool{
		"GET /api/v1/analytics/{report}":                         true,
		"GET /api/v1/tenders/{tender_id}/progress":               true,
		"GET /api/v1/workload":                                   true,
		"DELETE /api/v1/internal/tenants/{tenant_id}/read-model": true,
		"POST /api/v1/internal/tenants/{tenant_id}/rebuild":      true,
		"GET /api/v1/internal/tenants/{tenant_id}/rebuild":       true,
	}, ops)
}

func TestOperationsAndMessagesReturnACopyEachCall(t *testing.T) {
	ops, err := Operations()
	require.NoError(t, err)
	delete(ops, "GET /api/v1/workload")
	ops["GET /not-in-the-spec"] = true
	again, err := Operations()
	require.NoError(t, err)
	assert.True(t, again["GET /api/v1/workload"])
	assert.False(t, again["GET /not-in-the-spec"])

	msgs, err := Messages()
	require.NoError(t, err)
	delete(msgs, "TenderReceived")
	msgsAgain, err := Messages()
	require.NoError(t, err)
	assert.True(t, msgsAgain["TenderReceived"])
}

func TestOperationsIgnoresPathLevelKeysAndRejectsMalformedYAML(t *testing.T) {
	ops, err := operations([]byte("paths:\n  /x:\n    parameters: []\n    get: {}\n"))
	require.NoError(t, err)
	assert.Equal(t, map[string]bool{"GET /x": true}, ops)
	_, err = operations([]byte("paths: ["))
	assert.ErrorContains(t, err, "api/openapi.yaml")
}

func TestMessagesListsTheConsumedEventTypes(t *testing.T) {
	got, err := Messages()
	require.NoError(t, err)

	assert.True(t, got["TenderReceived"])
	assert.True(t, got["TenderTenantExchangeRatesChanged"])
	assert.True(t, got["WorkflowTaskCreated"])
	_, err = messages([]byte("components: ["))
	assert.ErrorContains(t, err, "api/asyncapi.yaml")
}
