package http

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/view"
)

type fakeProgress struct {
	got    []uuid.UUID
	reader identity.Identity
	out    view.Progress
	err    error
}

func (f *fakeProgress) Progress(ctx context.Context, tenderID uuid.UUID) (view.Progress, error) {
	f.got = append(f.got, tenderID)
	f.reader, _ = identity.From(ctx)
	return f.out, f.err
}

func progressRouter(t *testing.T, f *fakeProgress) http.Handler {
	t.Helper()
	r, err := NewRouter(Config{
		Gin: testGin, AppEnv: "dev", RequestDeadline: 30 * time.Second, DB: okPing(), Callers: testCallers,
		Routes: BuiltRoutes(Services{Callers: testCallers, Progress: f}),
	})
	require.NoError(t, err)
	return r
}

func TestTheProgressRouteAnswersTheServicesViewAsJSONForTheReaderInTheContext(t *testing.T) {
	tender, tenant := uuid.New(), uuid.New()
	asOf := time.Date(2026, 12, 1, 8, 0, 0, 0, time.UTC)
	f := &fakeProgress{out: view.Progress{TenderID: tender, AsOf: asOf, Deliverables: []view.ProgressDeliverable{{
		DeliverableID: uuid.MustParse("0198c0a2-0000-7000-8000-0000000000d1"), State: "in_progress", ContributingDepartmentIDs: []uuid.UUID{}, Sections: []view.ProgressSection{},
	}}}}

	w := send(progressRouter(t, f), "GET", "/api/v1/tenders/"+tender.String()+"/progress", gatewayHeaders(tenant))

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.JSONEq(t, `{"tender_id":"`+tender.String()+`","as_of":"2026-12-01T08:00:00Z","deliverables":[{
		"deliverable_id":"0198c0a2-0000-7000-8000-0000000000d1","deliverable_key":null,"owning_department_id":null,"contributing_department_ids":[],
		"state":"in_progress","owner_user_id":null,"due_at":null,"overdue":false,"holder":null,"step_due_at":null,"sections":[]}]}`, w.Body.String())
	assert.Equal(t, []uuid.UUID{tender}, f.got)
	assert.Equal(t, tenant, f.reader.TenantID)
}

func TestAProgressRequestTheRouteCannotTakeIsRefusedBeforeTheService(t *testing.T) {
	f := &fakeProgress{}
	r := progressRouter(t, f)

	for _, path := range []string{
		"/api/v1/tenders/not-a-uuid/progress",
		"/api/v1/tenders/" + uuid.NewString() + "/progress?from=2026-01-01",
		"/api/v1/tenders/" + uuid.NewString() + "/progress?cursor=",
	} {
		w := send(r, "GET", path, gatewayHeaders(uuid.New()))

		assert.Equal(t, http.StatusBadRequest, w.Code, path)
		assert.Contains(t, w.Body.String(), `"errorCode":"VALIDATION_FAILED"`, path)
	}
	assert.Empty(t, f.got)
}

func TestAServiceRefusalOfTheProgressViewKeepsItsStatusCodeAndRetryAfter(t *testing.T) {
	for _, c := range []struct {
		err    error
		status int
		code   string
		retry  string
	}{
		{errcode.New(errcode.TenderNotFound, ""), http.StatusNotFound, "TENDER_NOT_FOUND", ""},
		{errcode.New(errcode.TenderACLUnavailable, ""), http.StatusServiceUnavailable, "TENDER_ACL_UNAVAILABLE", ""},
		{errcode.New(errcode.DepartmentsUnavailable, ""), http.StatusServiceUnavailable, "DEPARTMENTS_UNAVAILABLE", ""},
		{errcode.New(errcode.ReadModelSeeding, "").WithRetryAfter(30 * time.Second), http.StatusServiceUnavailable, "READ_MODEL_SEEDING", "30"},
		{errors.New("boom"), http.StatusInternalServerError, "", ""},
	} {
		w := send(progressRouter(t, &fakeProgress{err: c.err}), "GET", "/api/v1/tenders/"+uuid.NewString()+"/progress", gatewayHeaders(uuid.New()))

		assert.Equal(t, c.status, w.Code, c.code)
		assert.Equal(t, c.retry, w.Header().Get("Retry-After"), c.code)
		if c.code != "" {
			assert.Contains(t, w.Body.String(), `"errorCode":"`+c.code+`"`)
		}
	}
}
