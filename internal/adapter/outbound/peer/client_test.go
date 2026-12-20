package peer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var tenant = uuid.MustParse("0198c0a2-0000-7000-8000-0000000000f1")

type answer struct {
	Name string `json:"name"`
}

func TestGetSendsTheSystemIdentityAndTheQueryAndDecodesTheAnswer(t *testing.T) {
	var got *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Clone(r.Context())
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"name":"export"}`))
	}))
	defer srv.Close()
	c := New("tender-service", srv.URL+"/prefix/", nil)

	var out answer
	err := c.Get(t.Context(), Call{Path: "/api/v1/x", Query: url.Values{"kind": {"tender"}}, Tenant: tenant, Timeout: 10 * time.Second, Response: &out})

	require.NoError(t, err)
	assert.Equal(t, "export", out.Name)
	assert.Equal(t, http.MethodGet, got.Method)
	assert.Equal(t, "/prefix/api/v1/x", got.URL.Path)
	assert.Equal(t, "tender", got.URL.Query().Get("kind"))
	assert.Equal(t, "iam-system", got.Header.Get("x-user-id"))
	assert.Equal(t, "iam-system", got.Header.Get("x-tenant-roles"))
	assert.Equal(t, tenant.String(), got.Header.Get("x-tenant-id"))
	assert.Equal(t, "application/json", got.Header.Get("Accept"))
}

func TestGetAnswersAStatusErrorWithTheProblemsCodeForAnyRefusal(t *testing.T) {
	for _, status := range []int{http.StatusBadRequest, http.StatusForbidden, http.StatusServiceUnavailable, http.StatusFound} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/problem+json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(`{"errorCode":"CALLER_NOT_ADMITTED"}`))
		}))
		c := New("workflow-engine", srv.URL, nil)

		err := c.Get(t.Context(), Call{Path: "/x", Tenant: tenant, Timeout: 10 * time.Second})

		var se *StatusError
		require.ErrorAs(t, err, &se, status)
		assert.Equal(t, status, se.Status)
		assert.Equal(t, "workflow-engine", se.Peer)
		assert.ErrorContains(t, err, "workflow-engine answered")
		if status != http.StatusFound {
			assert.Equal(t, "CALLER_NOT_ADMITTED", se.Code)
		}
		srv.Close()
	}
}

func TestGetOfAnAnswerThatIsNotAProblemKeepsNoCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusBadGateway) }))
	defer srv.Close()

	err := New("p", srv.URL, nil).Get(t.Context(), Call{Path: "/x", Tenant: tenant, Timeout: 10 * time.Second})

	var se *StatusError
	require.ErrorAs(t, err, &se)
	assert.Empty(t, se.Code)
}

func TestGetOfAPeerThatNeverAnswersEndsAtTheTimeoutAsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer srv.Close()

	err := New("p", srv.URL, nil).Get(t.Context(), Call{Path: "/x", Tenant: tenant, Timeout: 50 * time.Millisecond})

	assert.ErrorIs(t, err, ErrUnavailable)
	assert.ErrorIs(t, err, context.DeadlineExceeded)
}

func TestGetOfAPeerThatRefusesTheConnectionIsUnavailable(t *testing.T) {
	err := New("p", "http://127.0.0.1:1", nil).Get(t.Context(), Call{Path: "/x", Tenant: tenant, Timeout: 10 * time.Second})

	assert.ErrorIs(t, err, ErrUnavailable)
}

func TestGetRefusesAnAnswerItCannotDecode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`not json`)) }))
	defer srv.Close()
	var out answer

	err := New("p", srv.URL, nil).Get(t.Context(), Call{Path: "/x", Tenant: tenant, Timeout: 10 * time.Second, Response: &out})

	assert.ErrorContains(t, err, "decode answer")
	assert.NotErrorIs(t, err, ErrUnavailable)
}

func TestGetBoundsTheAnswerItReads(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"name":"` + strings.Repeat("a", maxBody) + `"}`))
	}))
	defer srv.Close()
	var out answer

	err := New("p", srv.URL, nil).Get(t.Context(), Call{Path: "/x", Tenant: tenant, Timeout: 10 * time.Second, Response: &out})

	assert.ErrorContains(t, err, "decode answer")
}

func TestGetWithNoResponseTargetIgnoresTheBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	defer srv.Close()

	assert.NoError(t, New("p", srv.URL, nil).Get(t.Context(), Call{Path: "/x", Tenant: tenant, Timeout: 10 * time.Second}))
}

func TestGetRefusesARequestItCannotBuild(t *testing.T) {
	err := New("p", "http://example.invalid", nil).Get(t.Context(), Call{Path: "/\x7f", Tenant: tenant, Timeout: time.Second})

	assert.ErrorContains(t, err, "build request")
}
