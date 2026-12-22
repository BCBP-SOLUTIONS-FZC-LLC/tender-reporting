package peer

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/domain/identity"
	"github.com/BCBP-SOLUTIONS-FZC-LLC/tender-reporting/internal/core/port"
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

func TestAnAnswerThatBreaksOffWhileItIsReadIsUnavailableAndRetried(t *testing.T) {
	cases := map[string]struct {
		breakOff func(w http.ResponseWriter, r *http.Request)
		timeout  time.Duration
	}{
		// Returning short of the declared length closes the connection.
		"the connection closes": {func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Length", "100")
			_, _ = w.Write([]byte(`{"name":`))
		}, 10 * time.Second},
		"the attempt times out": {func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"name":`))
			_ = http.NewResponseController(w).Flush()
			<-r.Context().Done()
		}, time.Second},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var attempts atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				c.breakOff(w, r)
			}))
			defer srv.Close()
			var out answer

			err := New("p", srv.URL, nil).Get(t.Context(), Call{Path: "/x", Tenant: tenant, Timeout: c.timeout, Retries: 1, Response: &out})

			assert.ErrorIs(t, err, ErrUnavailable)
			assert.EqualValues(t, 2, attempts.Load())
		})
	}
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

// recorder keeps what the client reports to the dependency metric.
type recorder struct {
	port.NopMetrics
	calls []string
	took  []time.Duration
}

func (r *recorder) DependencyRequest(dependency, operation, outcome string, d time.Duration) {
	r.calls = append(r.calls, dependency+"/"+operation+"/"+outcome)
	r.took = append(r.took, d)
}

func TestACallAsAReaderForwardsTheReadersOwnIdentityInPlaceOfTheSystemCallers(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	reader, dept := uuid.New(), uuid.New()
	as := identity.Identity{
		TenantID: tenant, UserID: reader, Roles: []string{"tender_admin", "tender_user"},
		Departments: map[uuid.UUID]identity.Level{dept: identity.LevelApprover},
	}

	err := New("workflow-engine", srv.URL, nil).Get(t.Context(), Call{Path: "/x", Tenant: tenant, As: &as, Timeout: 10 * time.Second})

	require.NoError(t, err)
	assert.Equal(t, reader.String(), got.Get("x-user-id"))
	assert.Equal(t, tenant.String(), got.Get("x-tenant-id"))
	assert.Equal(t, "tender_admin,tender_user", got.Get("x-tenant-roles"))
	assert.Equal(t, dept.String()+":approver", got.Get("x-departments"))
}

func TestACallAsAReaderWithNoRolesOrDepartmentsSendsThemEmpty(t *testing.T) {
	var got http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r.Header.Clone()
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	as := identity.Identity{TenantID: tenant, UserID: uuid.New()}

	err := New("workflow-engine", srv.URL, nil).Get(t.Context(), Call{Path: "/x", Tenant: tenant, As: &as, Timeout: 10 * time.Second})

	require.NoError(t, err)
	assert.Contains(t, got, "X-Tenant-Roles", "an empty x-tenant-roles is a caller with no roles, which the engine expects present")
	assert.Empty(t, got.Get("x-tenant-roles"))
	assert.Empty(t, got.Get("x-departments"))
}

func TestDoPostsTheBodyAsJSON(t *testing.T) {
	var method, contentType, body string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		method, contentType, body = r.Method, r.Header.Get("Content-Type"), string(raw)
		_, _ = w.Write([]byte(`{"name":"ok"}`))
	}))
	defer srv.Close()
	var out answer

	err := New("tender-acl", srv.URL, nil).Do(t.Context(), Call{Method: http.MethodPost, Path: "/x", Body: map[string]int{"n": 1}, Tenant: tenant, Timeout: 10 * time.Second, Response: &out})

	require.NoError(t, err)
	assert.Equal(t, http.MethodPost, method)
	assert.Equal(t, "application/json", contentType)
	assert.JSONEq(t, `{"n":1}`, body)
	assert.Equal(t, "ok", out.Name)
}

func TestDoRefusesABodyItCannotEncode(t *testing.T) {
	err := New("p", "http://example.invalid", nil).Do(t.Context(), Call{Method: http.MethodPost, Path: "/x", Body: make(chan int), Tenant: tenant, Timeout: time.Second})

	assert.ErrorContains(t, err, "encode body")
}

func TestDoRetriesAnUnavailablePeerAndAServerErrorOnceAsAsked(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		_, _ = w.Write([]byte(`{"name":"second"}`))
	}))
	defer srv.Close()
	var out answer

	err := New("p", srv.URL, nil).Do(t.Context(), Call{Path: "/x", Tenant: tenant, Timeout: 10 * time.Second, Retries: 1, Response: &out})

	require.NoError(t, err)
	assert.Equal(t, "second", out.Name)
	assert.EqualValues(t, 2, attempts.Load())
}

func TestDoGivesUpAfterItsRetriesAndNeverRetriesARefusal(t *testing.T) {
	var attempts atomic.Int32
	var status atomic.Int32
	status.Store(http.StatusServiceUnavailable)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.WriteHeader(int(status.Load()))
	}))
	defer srv.Close()
	c := New("p", srv.URL, nil)

	err := c.Do(t.Context(), Call{Path: "/x", Tenant: tenant, Timeout: 10 * time.Second, Retries: 1})
	var se *StatusError
	require.ErrorAs(t, err, &se)
	assert.EqualValues(t, 2, attempts.Load())

	attempts.Store(0)
	status.Store(http.StatusBadRequest)
	err = c.Do(t.Context(), Call{Path: "/x", Tenant: tenant, Timeout: 10 * time.Second, Retries: 3})
	require.ErrorAs(t, err, &se)
	assert.EqualValues(t, 1, attempts.Load())
}

func TestDoRetriesAPeerThatDoesNotAnswerWithinItsTimeout(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if attempts.Add(1) == 1 {
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	err := New("p", srv.URL, nil).Do(t.Context(), Call{Path: "/x", Tenant: tenant, Timeout: 100 * time.Millisecond, Retries: 1})

	assert.NoError(t, err)
	assert.EqualValues(t, 2, attempts.Load())
}

func TestEveryAttemptIsReportedToTheDependencyMetric(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if attempts.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer srv.Close()
	rec := &recorder{}
	c := New("tender-acl", srv.URL, nil).WithMetrics(rec)

	require.NoError(t, c.Do(t.Context(), Call{Operation: "batch_check", Path: "/x", Tenant: tenant, Timeout: 10 * time.Second, Retries: 1}))
	require.Error(t, New("tender-acl", "http://127.0.0.1:1", nil).WithMetrics(rec).Do(t.Context(), Call{Operation: "batch_check", Path: "/x", Tenant: tenant, Timeout: 10 * time.Second}))

	assert.Equal(t, []string{"tender-acl/batch_check/error", "tender-acl/batch_check/success", "tender-acl/batch_check/error"}, rec.calls)
	for _, d := range rec.took {
		assert.GreaterOrEqual(t, d, time.Duration(0))
	}
}
