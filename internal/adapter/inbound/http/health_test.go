package http

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func okPing() Pinger   { return PingFunc(func(context.Context) error { return nil }) }
func downPing() Pinger { return PingFunc(func(context.Context) error { return errors.New("down") }) }

func probeEngine(t *testing.T, db Pinger, info []Dependency, shuttingDown func() bool) *gin.Engine {
	t.Helper()
	r := gin.New()
	r.GET("/readyz", readyz(db, info, shuttingDown))
	return r
}

func TestReadyzIsReadyWhenTheDatabaseAnswers(t *testing.T) {
	w := send(probeEngine(t, okPing(), nil, nil), "GET", "/readyz", nil)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.Contains(t, w.Body.String(), `"status":"ready"`)
	assert.Contains(t, w.Body.String(), `"database":"ok"`)
}

func TestReadyzFailsWhenTheDatabaseDoesNotAnswer(t *testing.T) {
	w := send(probeEngine(t, downPing(), nil, nil), "GET", "/readyz", nil)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Contains(t, w.Body.String(), `"status":"unavailable"`)
}

func TestReadyzReportsPeersAndNeverGatesOnThem(t *testing.T) {
	info := []Dependency{{Name: "tender-service", Ping: downPing()}, {Name: "catalog", Ping: okPing()}}

	w := send(probeEngine(t, okPing(), info, nil), "GET", "/readyz", nil)

	assert.Equal(t, http.StatusOK, w.Code, "a peer that is down does not make the service unready (LLD §8.1 item 1)")
	assert.Contains(t, w.Body.String(), `"tender-service":"unavailable"`)
	assert.Contains(t, w.Body.String(), `"catalog":"ok"`)
}

func TestReadyzAsksEveryPeerOnceAndBesideTheDatabase(t *testing.T) {
	// Each ping waits for the others to have started, so the test only finishes when all three run at the same time.
	started := map[string]chan struct{}{"database": make(chan struct{}), "tender-service": make(chan struct{}), "catalog": make(chan struct{})}
	calls := map[string]*atomic.Int32{"database": {}, "tender-service": {}, "catalog": {}}
	ping := func(name string) Pinger {
		return PingFunc(func(ctx context.Context) error {
			calls[name].Add(1)
			close(started[name])
			for other, ch := range started {
				if other == name {
					continue
				}
				select {
				case <-ch:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			return nil
		})
	}
	info := []Dependency{{Name: "tender-service", Ping: ping("tender-service")}, {Name: "catalog", Ping: ping("catalog")}}

	w := send(probeEngine(t, ping("database"), info, nil), "GET", "/readyz", nil)

	assert.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"status":"ready","checks":{"database":"ok"},"info":{"tender-service":"ok","catalog":"ok"}}`, w.Body.String())
	for name, n := range calls {
		assert.EqualValues(t, 1, n.Load(), name)
	}
}

func TestReadyzFailsWhileShuttingDown(t *testing.T) {
	w := send(probeEngine(t, okPing(), nil, func() bool { return true }), "GET", "/readyz", nil)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Contains(t, w.Body.String(), "shutting_down")
}

func TestReadyzFailsWhenTheDatabasePingRunsPastTheOneSecondDeadline(t *testing.T) {
	// The ping blocks until the request's own deadline and returns its error, as a pool does (LLD §8.1 item 1).
	blocked := PingFunc(func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})

	w := send(probeEngine(t, blocked, nil, nil), "GET", "/readyz", nil)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Contains(t, w.Body.String(), `"status":"unavailable"`)
	assert.Contains(t, w.Body.String(), `"database":"unavailable"`)
}

func TestReadyzDoesNotWaitForAPeerThatNeverAnswers(t *testing.T) {
	release := make(chan struct{})
	var pings, served sync.WaitGroup
	hung := PingFunc(func(context.Context) error {
		defer pings.Done()
		<-release // ignores its context, as a peer client that does not honour one would
		return nil
	})
	pings.Add(1)
	t.Cleanup(func() {
		close(release)
		pings.Wait()
		served.Wait()
	})
	info := []Dependency{{Name: "tender-service", Ping: hung}, {Name: "catalog", Ping: okPing()}}

	done := make(chan *httptest.ResponseRecorder, 1)
	served.Add(1)
	go func() {
		defer served.Done()
		done <- send(probeEngine(t, okPing(), info, nil), "GET", "/readyz", nil)
	}()

	select {
	case w := <-done:
		assert.Equal(t, http.StatusOK, w.Code, "a peer never gates readiness (LLD §8.1 item 1)")
		assert.Contains(t, w.Body.String(), `"tender-service":"unavailable"`)
		assert.Contains(t, w.Body.String(), `"catalog":"ok"`)
		assert.Contains(t, w.Body.String(), `"database":"ok"`)
	case <-time.After(30 * time.Second):
		t.Fatal("/readyz is held open by a peer that never answers")
	}
}

func TestHeadReadyzAnswers200WithNoBodyWhileTheDatabaseAnswers(t *testing.T) {
	srv := httptest.NewServer(NewProbeRouter(Config{Gin: testGin, AppEnv: "dev", DB: okPing()}))
	defer srv.Close()

	assert.Equal(t, http.StatusOK, headStatus(t, srv.URL+"/readyz"))
}

func TestHeadReadyzFailsWhileShuttingDownAndPingsNothing(t *testing.T) {
	var pings atomic.Int32
	db := PingFunc(func(context.Context) error { pings.Add(1); return nil })

	r := NewProbeRouter(Config{Gin: testGin, AppEnv: "dev", DB: db, ShuttingDown: func() bool { return true }})

	w := send(r, "HEAD", "/readyz", nil)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Zero(t, pings.Load(), "a pod that is shutting down asks nothing")
}

func TestHeadHealthzFailsWhileTheLivenessCheckFails(t *testing.T) {
	r := NewProbeRouter(Config{Gin: testGin, AppEnv: "dev", DB: okPing(), Live: func() bool { return false }})

	assert.Equal(t, http.StatusServiceUnavailable, send(r, "HEAD", "/healthz", nil).Code)
}

// headStatus sends a HEAD request and returns the status, checking that the answer carries no body.
func headStatus(t *testing.T, url string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodHead, url, nil)
	require.NoError(t, err)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	assert.Empty(t, body, "a HEAD answer carries no body")
	return resp.StatusCode
}

func TestHealthzAnswersTheWorkloadsLiveness(t *testing.T) {
	alive := true
	r := gin.New()
	r.GET("/healthz", healthz(func() bool { return alive }))
	r.GET("/plain", healthz(nil))

	w := send(r, "GET", "/healthz", nil)
	require.Equal(t, http.StatusOK, w.Code)
	assert.JSONEq(t, `{"status":"ok"}`, w.Body.String())
	w = send(r, "GET", "/plain", nil)
	assert.Equal(t, http.StatusOK, w.Code, "no liveness check means alive")
	assert.JSONEq(t, `{"status":"ok"}`, w.Body.String())
	alive = false
	w = send(r, "GET", "/healthz", nil)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Contains(t, w.Body.String(), "stalled")
}
