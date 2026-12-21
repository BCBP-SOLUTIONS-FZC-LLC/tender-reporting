package tenderacl

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/adapter/outbound/peer"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/errcode"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
)

var (
	tenant = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000f1")
	user   = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000b1")
	now    = time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
)

func client(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := New(peer.New("tender-acl", srv.URL, nil), 10*time.Second)
	c.now = func() time.Time { return now }
	return c
}

func tenders(n int) []uuid.UUID {
	out := make([]uuid.UUID, n)
	for i := range out {
		out[i] = uuid.New()
	}
	return out
}

func TestGrantedTendersPostsTheBatchAndKeepsTheTendersWithAViewGrantThatHasNotExpired(t *testing.T) {
	ids := tenders(6)
	past, future := now.Add(-time.Hour).Format(time.RFC3339), now.Add(time.Hour).Format(time.RFC3339)
	var path, method, userHeader string
	var body struct {
		Items []struct {
			TenderID uuid.UUID `json:"tender_id"`
			UserID   uuid.UUID `json:"user_id"`
		} `json:"items"`
	}
	c := client(t, func(w http.ResponseWriter, r *http.Request) {
		path, method, userHeader = r.URL.Path, r.Method, r.Header.Get("x-tenant-id")
		require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
		_, _ = w.Write([]byte(`{"results":[
			{"has_access":true,"access_level":"view","expires_at":null},
			{"has_access":true,"access_level":"edit","expires_at":"` + future + `"},
			{"has_access":true,"access_level":"approve"},
			{"has_access":true,"access_level":"view","expires_at":"` + past + `"},
			{"has_access":false,"access_level":"none"},
			{"has_access":true,"access_level":"none"}]}`))
	})

	got, err := c.GrantedTenders(t.Context(), tenant, user, ids)

	require.NoError(t, err)
	assert.Equal(t, []uuid.UUID{ids[0], ids[1], ids[2]}, got)
	assert.Equal(t, http.MethodPost, method)
	assert.Equal(t, "/internal/tenants/"+tenant.String()+"/acl/batch-check", path)
	assert.Equal(t, tenant.String(), userHeader)
	require.Len(t, body.Items, 6)
	assert.Equal(t, ids[3], body.Items[3].TenderID)
	assert.Equal(t, user, body.Items[3].UserID)
}

func TestGrantedTendersAsksNothingForNoTender(t *testing.T) {
	c := client(t, func(http.ResponseWriter, *http.Request) { t.Error("no call expected") })

	got, err := c.GrantedTenders(t.Context(), tenant, user, nil)

	require.NoError(t, err)
	assert.Empty(t, got)
}

func TestGrantedTendersRefusesABatchOverFifty(t *testing.T) {
	c := client(t, func(http.ResponseWriter, *http.Request) { t.Error("no call expected") })

	_, err := c.GrantedTenders(t.Context(), tenant, user, tenders(port.MaxGrantBatch+1))

	assert.Error(t, err)
}

func TestGrantedTendersRetriesOnceOnAServerErrorThenAnswersUnavailable(t *testing.T) {
	var calls atomic.Int32
	c := client(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	})

	_, err := c.GrantedTenders(t.Context(), tenant, user, tenders(1))

	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.TenderACLUnavailable, e.Code)
	assert.Equal(t, int32(2), calls.Load())
}

func TestGrantedTendersAnswersUnavailableWhenThePeerIsNotReachable(t *testing.T) {
	c := New(peer.New("tender-acl", "http://127.0.0.1:1", nil), time.Second)

	_, err := c.GrantedTenders(t.Context(), tenant, user, tenders(1))

	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.TenderACLUnavailable, e.Code)
}

func TestAPeerRefusalIsAnInternalFaultAndNotRetried(t *testing.T) {
	var calls atomic.Int32
	c := client(t, func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	})

	_, err := c.GrantedTenders(t.Context(), tenant, user, tenders(1))

	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.InternalError, e.Code)
	assert.Equal(t, int32(1), calls.Load())
}

func TestAnAnswerWithTheWrongNumberOfResultsIsAnInternalFault(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"results":[]}`)) })

	_, err := c.GrantedTenders(t.Context(), tenant, user, tenders(2))

	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.InternalError, e.Code)
}

func TestAnUndecodableAnswerIsAnInternalFault(t *testing.T) {
	c := client(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`not json`)) })

	_, err := c.GrantedTenders(t.Context(), tenant, user, tenders(1))

	e, ok := errcode.As(err)
	require.True(t, ok)
	assert.Equal(t, errcode.InternalError, e.Code)
}
