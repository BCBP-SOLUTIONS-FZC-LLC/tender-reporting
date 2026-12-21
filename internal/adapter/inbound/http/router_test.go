package http

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/platform-gincommon/v2/pkg/gincommon"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

type countingMetrics struct {
	port.NopMetrics
	events []string
}

func (m *countingMetrics) SecurityEvent(e string) { m.events = append(m.events, e) }

var testGin = gincommon.Config{ServiceName: "tender-reporting", Domain: "tender_management", Environment: "dev"}

var testCallers = MeshCallers{TenderDeparture: "tender-app/tender-departure", Operator: "ops/operator"}

func newTestRouter(t *testing.T, db Pinger, m port.Metrics) *gin.Engine {
	t.Helper()
	r, err := NewRouter(Config{
		Gin: testGin, AppEnv: "dev", RequestDeadline: 30 * time.Second, DB: db, Callers: testCallers, Metrics: m,
	})
	require.NoError(t, err)
	return r
}

func send(r http.Handler, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestProbesNeedNoIdentityAndHealthzChecksNothing(t *testing.T) {
	r := newTestRouter(t, downPing(), nil)

	assert.Equal(t, http.StatusOK, send(r, "GET", "/healthz", nil).Code, "healthz never asks the database")
	assert.Equal(t, http.StatusOK, send(r, "HEAD", "/healthz", nil).Code)
	assert.Equal(t, http.StatusServiceUnavailable, send(r, "GET", "/readyz", nil).Code)
	assert.Equal(t, http.StatusServiceUnavailable, send(r, "HEAD", "/readyz", nil).Code)
	assert.Equal(t, http.StatusOK, send(newTestRouter(t, okPing(), nil), "GET", "/readyz", nil).Code)
}

func TestAProbeAnswersOnlyItsMethodsAndItsExactPath(t *testing.T) {
	r := newTestRouter(t, okPing(), nil)

	w := send(r, "POST", "/healthz", nil)
	assert.Equal(t, http.StatusMethodNotAllowed, w.Code)
	assert.Equal(t, "GET, HEAD", w.Header().Get("Allow"))

	for _, path := range []string{"/healthz/", "/readyz/"} {
		w := send(r, "GET", path, nil)
		assert.Equal(t, http.StatusNotFound, w.Code, path)
		assert.Empty(t, w.Header().Get("Location"), "%s is not redirected", path)
	}
}

func TestNewRouterReturnsTheErrorOfAnUnreadableSpec(t *testing.T) {
	boom := errors.New("spec unreadable")

	r, err := NewRouter(Config{
		Gin: testGin, DB: okPing(), Operations: func() (map[string]bool, error) { return nil, boom },
	})

	require.ErrorIs(t, err, boom)
	assert.Nil(t, r)
}

func TestTheProbeRouterServesOnlyTheProbes(t *testing.T) {
	r := NewProbeRouter(Config{Gin: testGin, AppEnv: "dev", DB: okPing(), Live: func() bool { return false }})

	assert.Equal(t, http.StatusServiceUnavailable, send(r, "GET", "/healthz", nil).Code, "a stalled worker is not alive")
	assert.Equal(t, http.StatusOK, send(r, "GET", "/readyz", nil).Code)
	assert.Equal(t, http.StatusNotFound, send(r, "GET", "/api/v1/workload", nil).Code)
}

func TestEveryUserOperationNeedsAnIdentity(t *testing.T) {
	r, err := NewRouter(Config{
		Gin: testGin, AppEnv: "dev", RequestDeadline: 30 * time.Second, DB: okPing(), Callers: testCallers,
		Routes: BuiltRoutes(Services{Callers: testCallers, Reports: &fakeReports{}, Progress: &fakeProgress{}, Workload: &fakeWorkload{}}),
	})
	require.NoError(t, err)
	paths := []string{"/api/v1/analytics/pipeline", "/api/v1/tenders/" + uuid.NewString() + "/progress", "/api/v1/workload"}

	for _, p := range paths {
		w := send(r, "GET", p, nil)

		assert.Equal(t, http.StatusUnauthorized, w.Code, p)
		assert.Contains(t, w.Body.String(), `"errorCode":"IDENTITY_MISSING"`, p)
	}
}

func TestEveryMeshOperationAdmitsOnlyItsCallerAndRefusesAnotherTenantsPath(t *testing.T) {
	m := &countingMetrics{}
	r, err := NewRouter(Config{
		Gin: testGin, AppEnv: "dev", RequestDeadline: 30 * time.Second, DB: okPing(), Callers: testCallers, Metrics: m,
		Routes: BuiltRoutes(Services{Callers: testCallers, Tenants: &fakeTenants{next: 1}}),
	})
	require.NoError(t, err)
	tenant := uuid.New()
	base := "/api/v1/internal/tenants/" + tenant.String()
	cases := []struct{ method, path, caller, other string }{
		{"DELETE", base + "/read-model", "tender-app/tender-departure", "ops/operator"},
		{"POST", base + "/rebuild", "ops/operator", "tender-app/tender-departure"},
		{"GET", base + "/rebuild", "ops/operator", "tender-app/tender-departure"},
	}

	for _, c := range cases {
		h := meshHeaders(tenant)
		h[headerClientCert] = "URI=spiffe://" + c.caller
		assert.Less(t, send(r, c.method, c.path, h).Code, 300, c.method+" "+c.path)

		h[headerClientCert] = "URI=spiffe://" + c.other
		w := send(r, c.method, c.path, h)
		assert.Equal(t, http.StatusForbidden, w.Code, c.method+" "+c.path)
		assert.Contains(t, w.Body.String(), `"errorCode":"CALLER_NOT_ADMITTED"`)
	}
	h := meshHeaders(tenant)
	h[headerClientCert] = "URI=spiffe://ops/operator"
	assert.Equal(t, http.StatusForbidden, send(r, "GET", "/api/v1/internal/tenants/"+uuid.NewString()+"/rebuild", h).Code, "TENANT_PATH_MISMATCH")

	assert.Equal(t, []string{"caller_not_admitted", "caller_not_admitted", "caller_not_admitted", "tenancy_violation"}, m.events)
}

func TestUnknownRouteAndMethodAreProblems(t *testing.T) {
	r := workloadRouter(t, &fakeWorkload{})

	assert.Equal(t, http.StatusNotFound, send(r, "GET", "/nowhere", nil).Code)
	assert.Equal(t, http.StatusNotFound, send(r, "GET", "/api/v1/nowhere", nil).Code, "no identity is asked of an unknown path")
	assert.Equal(t, http.StatusMethodNotAllowed, send(r, "DELETE", "/api/v1/workload", gatewayHeaders(uuid.New())).Code)
	assert.Equal(t, http.StatusMethodNotAllowed, send(r, "DELETE", "/api/v1/workload", nil).Code, "no identity is asked before the method is refused")
}

func TestARouterWithNoMetricsSinkStillRefusesASecurityEvent(t *testing.T) {
	r, err := NewRouter(Config{
		Gin: testGin, AppEnv: "dev", RequestDeadline: 30 * time.Second, DB: okPing(), Callers: testCallers,
		Routes: BuiltRoutes(Services{Callers: testCallers, Tenants: &fakeTenants{next: 1}}),
	})
	require.NoError(t, err)
	tenant := uuid.New()
	h := meshHeaders(tenant)
	h[headerClientCert] = "URI=spiffe://ops/operator"

	w := send(r, "DELETE", "/api/v1/internal/tenants/"+tenant.String()+"/read-model", h)

	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), `"errorCode":"CALLER_NOT_ADMITTED"`)
}

func TestTheProtectedChainRunsAfterTheIdentityAndBeforeTheHandler(t *testing.T) {
	tenant := uuid.New()
	type seen struct {
		identity identity.Identity
		platform bool
	}
	var user, mesh seen
	record := func(into *seen) gin.HandlerFunc {
		return func(c *gin.Context) {
			_, into.platform = gincommon.RequestContext(c)
			into.identity = Caller(c)
			c.Status(http.StatusNoContent)
		}
	}
	r, err := NewRouter(Config{
		Gin: testGin, AppEnv: "dev", RequestDeadline: 30 * time.Second, DB: okPing(), Callers: testCallers,
		Routes: Routes{
			User:     []Route{{Method: "GET", Path: "/workload", Handlers: []gin.HandlerFunc{record(&user)}}},
			Internal: []Route{{Method: "GET", Path: "/tenants/:tenant_id/rebuild", Callers: []string{"ops/operator"}, Handlers: []gin.HandlerFunc{record(&mesh)}}},
		},
	})
	require.NoError(t, err)
	h := meshHeaders(tenant)
	h[headerClientCert] = "URI=spiffe://ops/operator"

	require.Equal(t, http.StatusNoContent, send(r, "GET", "/api/v1/workload", gatewayHeaders(tenant)).Code)
	require.Equal(t, http.StatusNoContent, send(r, "GET", "/api/v1/internal/tenants/"+tenant.String()+"/rebuild", h).Code)

	assert.True(t, user.platform, "the platform's request context exists when the user handler runs")
	assert.Equal(t, tenant, user.identity.TenantID)
	assert.True(t, mesh.platform, "the platform's request context exists when the mesh handler runs")
	assert.True(t, mesh.identity.System)
	assert.Equal(t, tenant, mesh.identity.TenantID)
}

func TestNewRouterRefusesARouteOutsideTheSpec(t *testing.T) {
	_, err := NewRouter(Config{
		Gin: testGin, DB: okPing(),
		Routes: Routes{User: []Route{{Method: "GET", Path: "/nowhere", Handlers: []gin.HandlerFunc{func(*gin.Context) {}}}}},
	})
	assert.ErrorContains(t, err, "GET /api/v1/nowhere")

	_, err = NewRouter(Config{
		Gin: testGin, DB: okPing(),
		Routes: Routes{Internal: []Route{{Method: "GET", Path: "/nowhere", Handlers: []gin.HandlerFunc{func(*gin.Context) {}}}}},
	})
	assert.ErrorContains(t, err, "GET /api/v1/internal/nowhere")
}

func TestOutsideDevTheRouterRunsInReleaseMode(t *testing.T) {
	t.Cleanup(func() { gin.SetMode(gin.TestMode) })

	_, err := NewRouter(Config{Gin: testGin, DB: okPing(), AppEnv: "prod"})

	require.NoError(t, err)
	assert.Equal(t, gin.ReleaseMode, gin.Mode())
}

func TestMetricsHandlerServesOnlyMetrics(t *testing.T) {
	h := MetricsHandler()

	assert.Equal(t, http.StatusOK, send(h, "GET", "/metrics", nil).Code)
	assert.Equal(t, http.StatusNotFound, send(h, "GET", "/healthz", nil).Code)
}
