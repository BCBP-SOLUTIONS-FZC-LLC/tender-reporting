package engine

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

var (
	tenant = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000f1")
	tender = uuid.MustParse("0198c0a2-0000-7000-8000-000000000001")
	stage  = uuid.MustParse("0198c0a2-0000-7000-8000-000000000010")
	user   = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000b1")
)

func serve(t *testing.T, status int, body string, seen *http.Request) *Tasks {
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
	return NewTasks(peer.New("workflow-engine", srv.URL, nil), 10*time.Second)
}

// recorder keeps the dependency metric's calls.
type recorder struct {
	port.NopMetrics
	calls []string
}

func (r *recorder) DependencyRequest(dependency, operation, outcome string, _ time.Duration) {
	r.calls = append(r.calls, dependency+"/"+operation+"/"+outcome)
}

func TestOpenTasksRecordsItsCallOnTheDependencyMetric(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"items":[],"next_cursor":null}`))
	}))
	defer srv.Close()
	rec := &recorder{}
	tasks := NewTasks(peer.New("workflow-engine", srv.URL, nil).WithMetrics(rec), 10*time.Second)

	_, err := tasks.OpenTasks(t.Context(), tenant, "READY", "")

	require.NoError(t, err)
	assert.Equal(t, []string{"workflow-engine/task_list/success"}, rec.calls)
}

func TestOpenTasksReadsOnePageOfOneStatusAsTheSystemCaller(t *testing.T) {
	var seen http.Request
	body := `{"items":[{"id":"` + uuid.NewString() + `","subject_id":"` + tender.String() + `","business_key":"` + stage.String() + `","node_key":"prep",
		"department_id":"` + uuid.NewString() + `","status":"READY","due_at":null,"assignments":[{"user_id":"` + user.String() + `","is_lead":true}]}],"next_cursor":"c2"}`
	tasks := serve(t, 200, body, &seen)

	page, err := tasks.OpenTasks(t.Context(), tenant, "READY", "c1")

	require.NoError(t, err)
	assert.Equal(t, "/api/v1/internal/tasks", seen.URL.Path)
	query := seen.URL.Query()
	assert.Equal(t, tenant.String(), query.Get("tenant_id"))
	assert.Equal(t, "READY", query.Get("status"))
	assert.Equal(t, "100", query.Get("limit"))
	assert.Equal(t, "c1", query.Get("cursor"))
	assert.Equal(t, "iam-system", seen.Header.Get("x-user-id"))
	require.Len(t, page.Items, 1)
	assert.Equal(t, tender.String(), page.Items[0].SubjectID)
	assert.Equal(t, stage.String(), page.Items[0].BusinessKey)
	require.Len(t, page.Items[0].Assignments, 1)
	assert.True(t, page.Items[0].Assignments[0].IsLead)
	assert.Equal(t, "c2", page.NextCursor)
}

func TestOpenTasksOfTheLastPageSendsNoCursorAndEndsWithNone(t *testing.T) {
	var seen http.Request
	tasks := serve(t, 200, `{"items":[]}`, &seen)

	page, err := tasks.OpenTasks(t.Context(), tenant, "IN_PROGRESS", "")

	require.NoError(t, err)
	assert.False(t, seen.URL.Query().Has("cursor"))
	assert.Empty(t, page.Items)
	assert.Empty(t, page.NextCursor)
}

func TestOpenTasksKeepsThePeersRefusalAndItsOutage(t *testing.T) {
	_, err := serve(t, 403, `{"errorCode":"CALLER_NOT_ADMITTED"}`, nil).OpenTasks(t.Context(), tenant, "READY", "")
	var se *peer.StatusError
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "CALLER_NOT_ADMITTED", se.Code)

	tasks := NewTasks(peer.New("workflow-engine", "http://127.0.0.1:1", nil), 10*time.Second)
	_, err = tasks.OpenTasks(t.Context(), tenant, "READY", "")
	assert.ErrorIs(t, err, peer.ErrUnavailable)
}
