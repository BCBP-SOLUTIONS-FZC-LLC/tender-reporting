//go:build e2e

package e2e_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// serviceEnv is the environment of a server or worker that listens on port 0 and logs the addresses it bound.
func serviceEnv() map[string]string {
	env := baseEnv()
	env["HTTP_PORT"], env["METRICS_PORT"] = "0", "0"
	return env
}

type readiness struct {
	Status string            `json:"status"`
	Checks map[string]string `json:"checks"`
	Info   map[string]string `json:"info"`
}

func TestServerAnswersProbesAndStopsOnTerm(t *testing.T) {
	p := startProcess(t, "server", serviceEnv())
	base, metrics := p.baseURL(t, "http"), p.baseURL(t, "metrics")
	waitReady(t, p, base)

	status, _, body := get(t, base+"/healthz", nil)
	assert.Equal(t, 200, status)
	assert.JSONEq(t, `{"status":"ok"}`, string(body))

	status, _, body = get(t, base+"/readyz", nil)
	require.Equal(t, 200, status, string(body))
	var ready readiness
	require.NoError(t, json.Unmarshal(body, &ready))
	assert.Equal(t, "ready", ready.Status)
	assert.Equal(t, "ok", ready.Checks["database"])
	assert.Equal(t, map[string]string{"workflow-engine": "ok", "tender-acl": "ok", "catalog": "ok"}, ready.Info)

	status, _, body = get(t, base+"/api/v1/workload", nil)
	assert.Equal(t, 401, status)
	assert.Contains(t, string(body), "IDENTITY_MISSING")

	status, _, _ = get(t, base+"/api/v1/workload", map[string]string{
		"x-user-id": "0198c0a2-0000-7000-8000-0000000000a1", "x-tenant-id": "0198c0a2-0000-7000-8000-0000000000a2", "x-tenant-roles": "",
	})
	assert.Equal(t, 503, status, "the route is built and the tenant has no read model yet")

	status, _, body = get(t, metrics+"/metrics", nil)
	assert.Equal(t, 200, status)
	assert.Contains(t, string(body), "go_gc_duration_seconds")

	assert.Equal(t, 0, p.terminate(t), p.out.String())
}

func TestWorkerAnswersProbesAndStopsOnTerm(t *testing.T) {
	p := startProcess(t, "worker", serviceEnv())
	base, metrics := p.baseURL(t, "http"), p.baseURL(t, "metrics")
	waitReady(t, p, base)

	status, _, body := get(t, base+"/healthz", nil)
	assert.Equal(t, 200, status, string(body))
	status, _, body = get(t, base+"/readyz", nil)
	require.Equal(t, 200, status, string(body))
	var ready readiness
	require.NoError(t, json.Unmarshal(body, &ready))
	assert.Equal(t, map[string]string{"tender-service": "ok", "workflow-engine": "ok"}, ready.Info)
	status, _, _ = get(t, metrics+"/metrics", nil)
	assert.Equal(t, 200, status)

	assert.Equal(t, 0, p.terminate(t), p.out.String())
}

func TestServerStaysReadyWhenAPeerIsDown(t *testing.T) {
	env := serviceEnv()
	env["CATALOG_BASE_URL"] = "http://127.0.0.1:1"
	p := startProcess(t, "server", env)
	base := p.baseURL(t, "http")
	waitReady(t, p, base)

	_, _, body := get(t, base+"/readyz", nil)

	var ready readiness
	require.NoError(t, json.Unmarshal(body, &ready))
	assert.Equal(t, "ready", ready.Status, "peers are reported and never gate readiness")
	assert.Equal(t, "unavailable", ready.Info["catalog"])
	assert.Equal(t, 0, p.terminate(t), p.out.String())
}

func TestServerRefusesToStartAsTheWrongRole(t *testing.T) {
	env := serviceEnv()
	env["DATABASE_URL_FILE"] = env["WORKER_DATABASE_URL_FILE"]
	p := startProcess(t, "server", env)

	code := p.exit(t, readyDeadline)

	assert.NotEqual(t, 0, code)
	assert.Contains(t, p.out.String(), "unexpected role")
}
