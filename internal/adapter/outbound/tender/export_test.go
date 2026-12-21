package tender

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

var tenant = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000f1")

func serve(t *testing.T, status int, body string, seen *http.Request) *Export {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if seen != nil {
			*seen = *r.Clone(r.Context())
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return NewExport(peer.New("tender-service", srv.URL, nil), 10*time.Second)
}

func TestExportPageReadsOnePageOfAKindWithTheLimitAndTheCursor(t *testing.T) {
	var seen http.Request
	e := serve(t, 200, `{"kind":"record","as_of":"2026-12-01T10:00:00Z","items":[{"record_id":"a"},{"record_id":"b"}],"next_cursor":"c2"}`, &seen)

	page, err := e.ExportPage(t.Context(), tenant, "record", "c1")

	require.NoError(t, err)
	assert.Equal(t, "/api/v1/internal/tenants/"+tenant.String()+"/reporting-export", seen.URL.Path)
	assert.Equal(t, "record", seen.URL.Query().Get("kind"))
	assert.Equal(t, "500", seen.URL.Query().Get("limit"))
	assert.Equal(t, "c1", seen.URL.Query().Get("cursor"))
	assert.Equal(t, tenant.String(), seen.Header.Get("x-tenant-id"))
	assert.True(t, page.AsOf.Equal(time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)))
	require.Len(t, page.Items, 2)
	assert.JSONEq(t, `{"record_id":"b"}`, string(page.Items[1]))
	assert.Equal(t, "c2", page.NextCursor)
}

// recorder keeps the dependency metric's calls.
type recorder struct {
	port.NopMetrics
	calls []string
}

func (r *recorder) DependencyRequest(dependency, operation, outcome string, _ time.Duration) {
	r.calls = append(r.calls, dependency+"/"+operation+"/"+outcome)
}

func TestExportPageRecordsItsCallOnTheDependencyMetric(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"kind":"tender","as_of":"2026-12-01T10:00:00Z","items":[],"next_cursor":null}`))
	}))
	defer srv.Close()
	rec := &recorder{}
	e := NewExport(peer.New("tender-service", srv.URL, nil).WithMetrics(rec), 10*time.Second)

	_, err := e.ExportPage(t.Context(), tenant, "tender", "")

	require.NoError(t, err)
	assert.Equal(t, []string{"tender-service/reporting_export/success"}, rec.calls)
}

func TestExportPageOfTheFirstAndLastPageSendsNoCursorAndEndsWithNone(t *testing.T) {
	var seen http.Request
	e := serve(t, 200, `{"kind":"exchange_rates","as_of":"2026-12-01T10:00:00Z","items":[{"settings_version":0}],"next_cursor":null}`, &seen)

	page, err := e.ExportPage(t.Context(), tenant, "exchange_rates", "")

	require.NoError(t, err)
	assert.False(t, seen.URL.Query().Has("cursor"))
	assert.Empty(t, page.NextCursor)
}

func TestExportPageRefusesAnAnswerForAnotherKindOrWithNoSnapshotTime(t *testing.T) {
	for name, body := range map[string]string{
		"another kind": `{"kind":"tender","as_of":"2026-12-01T10:00:00Z","items":[]}`,
		"no snapshot":  `{"kind":"record","items":[]}`,
	} {
		_, err := serve(t, 200, body, nil).ExportPage(t.Context(), tenant, "record", "")

		assert.ErrorIs(t, err, ErrBadAnswer, name)
	}
}

func TestExportPageKeepsThePeersRefusalAndItsOutage(t *testing.T) {
	_, err := serve(t, 503, `{"errorCode":"RESTORE_HOLD"}`, nil).ExportPage(t.Context(), tenant, "tender", "")
	var se *peer.StatusError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, 503, se.Status)

	e := NewExport(peer.New("tender-service", "http://127.0.0.1:1", nil), 10*time.Second)
	_, err = e.ExportPage(t.Context(), tenant, "tender", "")
	assert.ErrorIs(t, err, peer.ErrUnavailable)
}
