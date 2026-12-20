package peer

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTheDependencyNamesAreThoseOfTheMetricsLabels(t *testing.T) {
	assert.Equal(t, []string{"tender-service", "workflow-engine", "tender-acl", "catalog"},
		[]string{TenderService, WorkflowEngine, TenderACL, Catalog}, "LLD §7.4 item 2")
}

func TestProbeAsksHealthzAndAcceptsA2xx(t *testing.T) {
	var path string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { path = r.URL.Path }))
	defer srv.Close()

	err := Probe(srv.Client(), srv.URL+"/")(context.Background())

	require.NoError(t, err)
	assert.Equal(t, "/healthz", path)
}

func TestProbeReportsAnErrorStatusAndATransportError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusServiceUnavailable) }))
	defer srv.Close()

	assert.ErrorContains(t, Probe(srv.Client(), srv.URL)(context.Background()), "status 503")
	assert.ErrorContains(t, Probe(http.DefaultClient, "http://127.0.0.1:1")(context.Background()), "probe")
	assert.ErrorContains(t, Probe(http.DefaultClient, "http://bad host")(context.Background()), "probe")
}
