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
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/report"
)

type fakeReports struct {
	got []report.Request
	out any
	err error
}

func (f *fakeReports) Report(_ context.Context, req report.Request) (any, error) {
	f.got = append(f.got, req)
	return f.out, f.err
}

func reportRouter(t *testing.T, f *fakeReports) http.Handler {
	t.Helper()
	r, err := NewRouter(Config{
		Gin: testGin, AppEnv: "dev", RequestDeadline: 30 * time.Second, DB: okPing(), Callers: testCallers,
		Routes: BuiltRoutes(Services{Callers: testCallers, Reports: f}),
	})
	require.NoError(t, err)
	return r
}

func TestAReportRouteAnswersTheServicesReportAsJSON(t *testing.T) {
	f := &fakeReports{out: map[string]any{"report": "hit-rate", "groups": []any{}}}
	r := reportRouter(t, f)

	w := send(r, "GET", "/api/v1/analytics/hit-rate?from=2026-01-01&to=2026-06-30&by=sector", gatewayHeaders(uuid.New()))

	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"report":"hit-rate","groups":[]}`, w.Body.String())
	require.Len(t, f.got, 1)
	assert.Equal(t, report.HitRate, f.got[0].Report)
	assert.Equal(t, report.BySector, f.got[0].By)
	assert.Equal(t, time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC), *f.got[0].From)
}

func TestARequestTheReportCannotTakeIsRefusedBeforeTheService(t *testing.T) {
	f := &fakeReports{}
	r := reportRouter(t, f)
	headers := gatewayHeaders(uuid.New())

	for _, path := range []string{
		"/api/v1/analytics/funnel",
		"/api/v1/analytics/pipeline?from=2026-01-01",
		"/api/v1/analytics/hit-rate",
		"/api/v1/analytics/hit-rate?from=2026-02-01&to=2026-01-01",
		"/api/v1/analytics/hit-rate?from=2026-01-01&to=2026-06-30&base_total=true",
	} {
		w := send(r, "GET", path, headers)

		assert.Equal(t, http.StatusBadRequest, w.Code, path)
		assert.Contains(t, w.Body.String(), `"errorCode":"VALIDATION_FAILED"`, path)
	}
	assert.Empty(t, f.got)
}

func TestAServiceRefusalKeepsItsStatusAndRetryAfter(t *testing.T) {
	f := &fakeReports{err: errcode.New(errcode.ReadModelSeeding, "").WithRetryAfter(30 * time.Second)}
	r := reportRouter(t, f)

	w := send(r, "GET", "/api/v1/analytics/pipeline", gatewayHeaders(uuid.New()))

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Equal(t, "30", w.Header().Get("Retry-After"))
	assert.Contains(t, w.Body.String(), `"errorCode":"READ_MODEL_SEEDING"`)
}

func TestAReportRouteNeedsAnIdentity(t *testing.T) {
	w := send(reportRouter(t, &fakeReports{}), "GET", "/api/v1/analytics/pipeline", nil)

	assert.Equal(t, http.StatusUnauthorized, w.Code)
}
