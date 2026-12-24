package http

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

type fakeTenants struct {
	cutoff   *time.Time
	requests int
	next     int32
	state    port.TenantState
	err      error
	deletes  []uuid.UUID
}

func (f *fakeTenants) RequestRebuild(_ context.Context, _ uuid.UUID, cutoff *time.Time) (int32, error) {
	f.requests++
	f.cutoff = cutoff
	return f.next, f.err
}

func (f *fakeTenants) Status(context.Context, uuid.UUID) (port.TenantState, error) {
	return f.state, f.err
}

func (f *fakeTenants) Delete(_ context.Context, id uuid.UUID) error {
	f.deletes = append(f.deletes, id)
	return f.err
}

func tenantRouter(t *testing.T, f *fakeTenants) http.Handler {
	t.Helper()
	r, err := NewRouter(Config{
		Gin: testGin, AppEnv: "dev", RequestDeadline: 30 * time.Second, DB: okPing(), Callers: testCallers,
		Routes: BuiltRoutes(Services{Callers: testCallers, Tenants: f}),
	})
	require.NoError(t, err)
	return r
}

func asCaller(tenant uuid.UUID, caller string) map[string]string {
	h := meshHeaders(tenant)
	h[headerClientCert] = "URI=spiffe://" + caller
	return h
}

func sendBody(r http.Handler, method, path, body string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestDeleteReadModelAnswers204ForTheDepartureCallerOnly(t *testing.T) {
	f := &fakeTenants{}
	r := tenantRouter(t, f)
	tenant := uuid.New()
	path := "/api/v1/internal/tenants/" + tenant.String() + "/read-model"

	w := sendBody(r, "DELETE", path, "", asCaller(tenant, "tender-app/tender-departure"))
	assert.Equal(t, http.StatusNoContent, w.Code)
	assert.Equal(t, []uuid.UUID{tenant}, f.deletes)
	assert.Empty(t, w.Body.String())

	w = sendBody(r, "DELETE", path, "", asCaller(tenant, "ops/operator"))
	assert.Equal(t, http.StatusForbidden, w.Code)
	assert.Contains(t, w.Body.String(), `"errorCode":"CALLER_NOT_ADMITTED"`)
	assert.Len(t, f.deletes, 1)
}

func TestDeleteReadModelWithRowsLeftAnswers503(t *testing.T) {
	f := &fakeTenants{err: errcode.New(errcode.ServiceUnavailable, "rows left")}
	tenant := uuid.New()

	w := sendBody(tenantRouter(t, f), "DELETE", "/api/v1/internal/tenants/"+tenant.String()+"/read-model", "", asCaller(tenant, "tender-app/tender-departure"))

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Contains(t, w.Body.String(), `"errorCode":"SERVICE_UNAVAILABLE"`)
}

func TestStartRebuildAnswers202WithTheNextGenerationAndPassesTheCutoff(t *testing.T) {
	f := &fakeTenants{next: 5}
	r := tenantRouter(t, f)
	tenant := uuid.New()
	path := "/api/v1/internal/tenants/" + tenant.String() + "/rebuild"
	headers := asCaller(tenant, "ops/operator")

	w := sendBody(r, "POST", path, `{"cutoff":"2026-12-01T10:00:00+02:00"}`, headers)
	require.Equal(t, http.StatusAccepted, w.Code)
	assert.JSONEq(t, `{"next_generation":5}`, w.Body.String())
	require.NotNil(t, f.cutoff)
	assert.True(t, f.cutoff.Equal(time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)))

	for _, body := range []string{"", "  ", "{}"} {
		f.cutoff = &time.Time{}
		w = sendBody(r, "POST", path, body, headers)
		assert.Equal(t, http.StatusAccepted, w.Code, body)
		assert.Nil(t, f.cutoff, body)
	}

	w = sendBody(r, "POST", path, "", asCaller(tenant, "tender-app/tender-departure"))
	assert.Equal(t, http.StatusForbidden, w.Code)
}

func TestStartRebuildRefusesABodyThatIsNotARebuildRequest(t *testing.T) {
	f := &fakeTenants{next: 5}
	r := tenantRouter(t, f)
	tenant := uuid.New()
	path := "/api/v1/internal/tenants/" + tenant.String() + "/rebuild"

	for _, body := range []string{`{"cutoff":"yesterday"}`, `{"cutoff":null}`, `{"cutoff":5}`, `null`, `{"cutoff":"2026-12-01T10:00:00Z","extra":1}`, `[]`, `{"cutoff":"2026-12-01T10:00:00Z"} {}`, `nope`} {
		w := sendBody(r, "POST", path, body, asCaller(tenant, "ops/operator"))

		assert.Equal(t, http.StatusBadRequest, w.Code, body)
		assert.Contains(t, w.Body.String(), `"errorCode":"VALIDATION_FAILED"`, body)
	}
	assert.Zero(t, f.requests)
}

func TestStartRebuildRefusesABodyOverItsBoundRatherThanCutIt(t *testing.T) {
	f := &fakeTenants{next: 5}
	r := tenantRouter(t, f)
	tenant := uuid.New()
	path := "/api/v1/internal/tenants/" + tenant.String() + "/rebuild"
	request := `{"cutoff":"2026-12-01T10:00:00Z"}`
	padded := func(size int) string { return strings.Repeat(" ", size-len(request)) + request }

	// Cut at the bound, the longer body is blank, which would ask for a rebuild without its cutoff.
	for _, body := range []string{padded(maxRebuildBody + len(request)), padded(maxRebuildBody + 1)} {
		w := sendBody(r, "POST", path, body, asCaller(tenant, "ops/operator"))

		assert.Equal(t, http.StatusBadRequest, w.Code)
		assert.Contains(t, w.Body.String(), `"errorCode":"VALIDATION_FAILED"`)
	}
	assert.Zero(t, f.requests)

	w := sendBody(r, "POST", path, padded(maxRebuildBody), asCaller(tenant, "ops/operator"))

	assert.Equal(t, http.StatusAccepted, w.Code, "a body of the bound itself is read whole")
}

func TestStartRebuildOfADeletedTenantAnswers409AndAnUnreadableBodyIsRefused(t *testing.T) {
	f := &fakeTenants{err: errcode.New(errcode.TenantDeleted, "")}
	tenant := uuid.New()

	w := sendBody(tenantRouter(t, f), "POST", "/api/v1/internal/tenants/"+tenant.String()+"/rebuild", "", asCaller(tenant, "ops/operator"))

	assert.Equal(t, http.StatusConflict, w.Code)
	assert.Contains(t, w.Body.String(), `"errorCode":"TENANT_DELETED"`)

	req := httptest.NewRequest("POST", "/api/v1/internal/tenants/"+tenant.String()+"/rebuild", errReader{})
	for k, v := range asCaller(tenant, "ops/operator") {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	tenantRouter(t, f).ServeHTTP(rec, req)
	assert.Equal(t, http.StatusBadRequest, rec.Code)
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("broken") }

func TestGetRebuildAnswersTheStatusInUTCWithNullsForWhatIsUnset(t *testing.T) {
	gen := int32(3)
	lease := time.Date(2026, 12, 1, 12, 0, 0, 0, time.FixedZone("x", 7200))
	f := &fakeTenants{state: port.TenantState{CurrentGeneration: 2, RebuildingGeneration: &gen, NextGeneration: 4, RebuildLeaseUntil: &lease}}
	tenant := uuid.New()

	w := sendBody(tenantRouter(t, f), "GET", "/api/v1/internal/tenants/"+tenant.String()+"/rebuild", "", asCaller(tenant, "ops/operator"))

	require.Equal(t, http.StatusOK, w.Code)
	var got map[string]any
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &got))
	assert.Equal(t, map[string]any{
		"current_generation": float64(2), "rebuilding_generation": float64(3), "rebuild_requested_at": nil,
		"rebuild_lease_until": "2026-12-01T10:00:00Z", "restore_cutoff": nil, "seeded_at": nil, "last_applied_at": nil, "deleted_at": nil,
	}, got)
}

func TestGetRebuildOfAnUnknownTenantAnswers404(t *testing.T) {
	f := &fakeTenants{err: errcode.New(errcode.TenantNotFound, "")}
	tenant := uuid.New()

	w := sendBody(tenantRouter(t, f), "GET", "/api/v1/internal/tenants/"+tenant.String()+"/rebuild", "", asCaller(tenant, "ops/operator"))

	assert.Equal(t, http.StatusNotFound, w.Code)
	assert.Contains(t, w.Body.String(), `"errorCode":"TENANT_NOT_FOUND"`)
}
