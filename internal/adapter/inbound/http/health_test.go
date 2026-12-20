package http

import (
	"context"
	"errors"
	"net/http"
	"testing"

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

func TestReadyzFailsWhileShuttingDown(t *testing.T) {
	w := send(probeEngine(t, okPing(), nil, func() bool { return true }), "GET", "/readyz", nil)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Contains(t, w.Body.String(), "shutting_down")
}

func TestHealthzAnswersTheWorkloadsLiveness(t *testing.T) {
	alive := true
	r := gin.New()
	r.GET("/healthz", healthz(func() bool { return alive }))
	r.GET("/plain", healthz(nil))

	require.Equal(t, http.StatusOK, send(r, "GET", "/healthz", nil).Code)
	assert.Equal(t, http.StatusOK, send(r, "GET", "/plain", nil).Code, "no liveness check means alive")
	alive = false
	w := send(r, "GET", "/healthz", nil)

	assert.Equal(t, http.StatusServiceUnavailable, w.Code)
	assert.Contains(t, w.Body.String(), "stalled")
}
